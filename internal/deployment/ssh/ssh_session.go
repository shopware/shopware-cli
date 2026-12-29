package ssh

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/shopware/shopware-cli/internal/archiver"
	"github.com/shopware/shopware-cli/internal/ci"
	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// SSH rollout wire-protocol actions and acknowledgements.
const (
	sshRolloutUpload    = "UPLOAD"
	sshRolloutCached    = "CACHED"
	sshRolloutReuse     = "REUSE"
	sshRolloutUnchanged = "UNCHANGED"
	sshRolloutPrepare   = "PREPARE"
	sshRolloutContinue  = "CONTINUE"
	sshRolloutStaged    = "STAGED"
	sshRolloutReady     = "READY"
	sshRolloutActivate  = "ACTIVATE"
	sshRolloutActive    = "ACTIVE"
)

type sshDeploymentSession struct {
	stdin      *os.File
	stdinRead  *os.File
	stdout     *io.PipeReader
	reader     *bufio.Reader
	input      sshRolloutInput
	result     deployment.Rollout
	unchanged  bool
	reused     bool
	output     io.Writer
	sections   ci.Helper
	waitDone   chan struct{}
	waitResult runtime.Result
	waitErr    error
	closed     bool
}

// hostWriter is private to one stream; the shared downstream writer serializes
// complete prefixed lines across all remote processes.
type hostWriter struct {
	output  io.Writer
	name    string
	pending []byte
}

func (w *hostWriter) Write(data []byte) (int, error) {
	for _, b := range data {
		w.pending = append(w.pending, b)
		if b == '\n' || len(w.pending) >= 8192 {
			if err := w.flush(); err != nil {
				return 0, err
			}
		}
	}
	return len(data), nil
}

func (w *hostWriter) flush() error {
	if len(w.pending) == 0 {
		return nil
	}
	line := "[" + w.name + "] " + strings.TrimSuffix(string(w.pending), "\n") + "\n"
	w.pending = w.pending[:0]
	_, err := io.WriteString(w.output, line)
	return err
}

func (s *SSH) openDeploymentSession(ctx context.Context, input sshRolloutInput, output io.Writer, useSections bool) (*sshDeploymentSession, error) {
	if s.runner == nil {
		return nil, errors.New("cannot start deployment session: SSH runtime is not configured")
	}
	input = s.rolloutInput(input)
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	payload, err := deploymentPayload("deploy")
	if err != nil {
		return nil, err
	}

	// Pass an OS pipe as stdin so local runtimes attach the FD directly to the
	// child process and Wait never stalls if the remote exits before EOF.
	stdinRead, stdinWrite, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("cannot create deployment stdin pipe: %w", err)
	}
	stdoutRead, stdoutWrite := io.Pipe()

	proc, err := s.runner.Start(ctx, runtime.Command{
		Name: "php",
		Args: payload.PHPArgs(string(data)),
	}, runtime.Options{
		Stdin:  stdinRead,
		Stdout: stdoutWrite,
		Stderr: output,
	})
	if err != nil {
		_ = stdinRead.Close()
		_ = stdinWrite.Close()
		_ = stdoutRead.Close()
		_ = stdoutWrite.Close()
		return nil, err
	}

	session := &sshDeploymentSession{
		stdin:     stdinWrite,
		stdinRead: stdinRead,
		stdout:    stdoutRead,
		reader:    bufio.NewReader(stdoutRead),
		input:     input,
		output:    output,
		waitDone:  make(chan struct{}),
	}
	if useSections {
		session.sections = ci.New(output)
	}

	go func() {
		defer close(session.waitDone)
		session.waitResult, session.waitErr = proc.Wait()
		_ = stdoutWrite.Close()
	}()

	if _, err := io.Copy(stdinWrite, payload.Stdin()); err != nil {
		closeErr := session.close()
		return nil, fmt.Errorf("cannot send deployment PHP archive: %w", errors.Join(err, closeErr))
	}
	return session, nil
}

// beginClose closes stdin without waiting, so every cohort host observes EOF
// and releases its deployment lock concurrently instead of behind a slow peer.
func (s *sshDeploymentSession) beginClose() {
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
	}
}

func (s *sshDeploymentSession) close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	// EOF never authorizes preparation or activation. Completed cohort nodes
	// wait for this EOF too, keeping their lock until every activation finishes.
	s.beginClose()
	if s.stdout != nil {
		// Drain unread trailing output so runtime output forwarding cannot block
		// before Wait completes.
		_, _ = io.Copy(io.Discard, s.stdout)
		_ = s.stdout.Close()
	}
	<-s.waitDone
	if s.stdinRead != nil {
		_ = s.stdinRead.Close()
		s.stdinRead = nil
	}
	err := s.waitErr
	if err == nil && s.waitResult.ExitCode != 0 {
		err = &runtime.ExitError{Code: s.waitResult.ExitCode, Signal: s.waitResult.Signal}
	}
	if output, ok := s.output.(*hostWriter); ok {
		err = errors.Join(err, output.flush())
	}
	return err
}

func (s *sshDeploymentSession) runSingle(ctx context.Context, archive io.Reader) error {
	if err := s.stage(ctx, archive); err != nil {
		return err
	}
	if err := s.prepare(ctx); err != nil {
		return err
	}
	return s.activate(ctx)
}

func (s *sshDeploymentSession) stage(ctx context.Context, archive io.Reader) error {
	return stageSSHDeployment(ctx, s.stdin, s.reader, archive, s.input, s.sections, &s.result, &s.unchanged, &s.reused)
}

func (s *sshDeploymentSession) prepare(ctx context.Context) error {
	if s.unchanged {
		return nil
	}
	if s.input.Coordinated {
		if err := s.authorize(ctx, sshRolloutPrepare); err != nil {
			return err
		}
	}
	// Use a separate prefix buffer: remote stderr may still be writing to s.output.
	warningOutput := s.output
	if host, ok := warningOutput.(*hostWriter); ok {
		warningOutput = &hostWriter{output: host.output, name: host.name}
	}
	return prepareSSHDeployment(ctx, s.reader, s.input, s.reused, s.sections, warningOutput)
}

func (s *sshDeploymentSession) activate(ctx context.Context) error {
	if s.unchanged {
		return nil
	}
	return activateSSHDeployment(ctx, s.stdin, s.reader, s.input, s.sections, &s.result)
}

func (s *sshDeploymentSession) authorize(ctx context.Context, action string) error {
	return authorizeSSHDeployment(ctx, s.stdin, action, s.input.Reference)
}

func authorizeSSHDeployment(ctx context.Context, stdin io.Writer, action, reference string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := fmt.Fprintln(stdin, action+" "+reference)
	return err
}

func exchangeSSHDeployment(ctx context.Context, stdin io.Writer, stdout *bufio.Reader, archive io.Reader, input sshRolloutInput, output io.Writer) (deployment.Rollout, error) {
	sections := ci.New(output)
	var result deployment.Rollout
	var unchanged, reused bool
	if err := stageSSHDeployment(ctx, stdin, stdout, archive, input, sections, &result, &unchanged, &reused); err != nil {
		return deployment.Rollout{}, err
	}
	if unchanged {
		return result, nil
	}
	if err := prepareSSHDeployment(ctx, stdout, input, reused, sections, output); err != nil {
		return deployment.Rollout{}, err
	}
	if err := activateSSHDeployment(ctx, stdin, stdout, input, sections, &result); err != nil {
		return deployment.Rollout{}, err
	}
	return result, nil
}

func stageSSHDeployment(
	ctx context.Context,
	stdin io.Writer,
	stdout *bufio.Reader,
	archive io.Reader,
	input sshRolloutInput,
	sections ci.Helper,
	result *deployment.Rollout,
	unchanged *bool,
	reused *bool,
) error {
	action, err := readRolloutAction(stdout, input.Reference)
	if err != nil {
		return fmt.Errorf("negotiate deployment: %w", err)
	}
	if input.Action == sshDeploymentActivate && action != sshRolloutReuse && action != sshRolloutUnchanged {
		return fmt.Errorf("unexpected archive operation %s during retained deployment activation", action)
	}
	if action == sshRolloutUnchanged {
		reference, err := readRolloutLine(stdout)
		if err != nil {
			return err
		}
		if !sshReleaseNamePattern.MatchString(reference) {
			return fmt.Errorf("invalid existing rollout reference %q", reference)
		}
		if err := readRolloutResult(stdout, result); err != nil {
			return err
		}
		if !result.Active || !result.Unchanged || result.Reference != reference {
			return errors.New("invalid unchanged rollout result")
		}
		*unchanged = true
		return nil
	}
	if action == sshRolloutReuse {
		*reused = true
		if input.Coordinated {
			return readRolloutMessage(stdout, sshRolloutStaged+" "+input.Reference)
		}
		return nil
	}
	if action == sshRolloutUpload && archive == nil {
		return errors.New("archive upload requested without an archive")
	}

	upload := action == sshRolloutUpload
	var artifactSection ci.Section
	if sections != nil {
		name := "Using cached deployment artifact"
		if upload {
			name = "Uploading deployment artifact"
		}
		artifactSection = sections.Section(name)
	}
	if upload {
		_, err = io.CopyN(stdin, archiver.ContextReader(ctx, archive), input.Size)
	}
	if artifactSection != nil {
		artifactSection.End()
	}
	if err != nil {
		return fmt.Errorf("upload deployment archive: %w", err)
	}

	if err := readRolloutMessage(stdout, sshRolloutPrepare+" "+input.Reference); err != nil {
		return fmt.Errorf("start release preparation: %w", err)
	}
	if err := authorizeSSHDeployment(ctx, stdin, sshRolloutContinue, input.Reference); err != nil {
		return err
	}
	if input.Coordinated {
		return readRolloutMessage(stdout, sshRolloutStaged+" "+input.Reference)
	}
	return nil
}

func prepareSSHDeployment(
	ctx context.Context,
	stdout *bufio.Reader,
	input sshRolloutInput,
	reused bool,
	sections ci.Helper,
	output io.Writer,
) error {
	var section ci.Section
	if sections != nil {
		name := "Preparing release"
		if reused {
			name = "Reusing prepared release"
		}
		section = sections.Section(name)
		defer section.End()
	}
	if reused {
		return readRolloutMessage(stdout, sshRolloutReady+" "+input.Reference)
	}
	if err := waitForSSHPreparation(ctx, stdout, input.Reference, output); err != nil {
		return fmt.Errorf("prepare release: %w", err)
	}
	return nil
}

func activateSSHDeployment(
	ctx context.Context,
	stdin io.Writer,
	stdout *bufio.Reader,
	input sshRolloutInput,
	sections ci.Helper,
	result *deployment.Rollout,
) error {
	if sections != nil {
		section := sections.Section("Activating release")
		defer section.End()
	}
	if err := authorizeSSHDeployment(ctx, stdin, sshRolloutActivate, input.Reference); err != nil {
		return err
	}
	if err := readRolloutMessage(stdout, sshRolloutActive+" "+input.Reference); err != nil {
		return err
	}
	if err := readRolloutResult(stdout, result); err != nil {
		return err
	}
	if !result.Active || result.Unchanged || result.Reference != input.Reference {
		return errors.New("invalid activation result")
	}
	return nil
}

// readRolloutLine reads a single newline-terminated protocol message within the
// reader's buffer size. Helper output belongs on stderr.
func readRolloutLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(line), "\n"), nil
}

func readRolloutResult(reader *bufio.Reader, result *deployment.Rollout) error {
	line, err := readRolloutLine(reader)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(line), result); err != nil {
		return fmt.Errorf("cannot decode SSH rollout result: %w", err)
	}
	return nil
}

func readRolloutAction(reader *bufio.Reader, reference string) (string, error) {
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	action, id, ok := strings.Cut(strings.TrimSuffix(string(line), "\n"), " ")
	if ok && id == reference {
		switch action {
		case sshRolloutUpload, sshRolloutCached, sshRolloutReuse, sshRolloutUnchanged:
			return action, nil
		}
	}
	return "", fmt.Errorf("unexpected SSH deployment response %q", line)
}

func readRolloutMessage(reader *bufio.Reader, expected string) error {
	// Bound protocol messages; helper output belongs on stderr.
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return err
	}
	if strings.TrimSuffix(string(line), "\n") != expected {
		return fmt.Errorf("unexpected SSH deployment response %q", line)
	}
	return nil
}
