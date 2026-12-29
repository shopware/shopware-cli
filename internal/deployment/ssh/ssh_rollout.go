package ssh

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/shopware/shopware-cli/internal/archiver"
	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/shop"
)

var sshReleaseNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

type synchronizedWriter struct {
	mutex  sync.Mutex
	output io.Writer
}

func (w *synchronizedWriter) Write(data []byte) (int, error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	return w.output.Write(data)
}

func (w *synchronizedWriter) UnwrapWriter() io.Writer {
	return w.output
}

// sshDeploymentAction values match the action dispatch in php/commands/deploy.php.
type sshDeploymentAction string

const (
	sshDeploymentRollout    sshDeploymentAction = ""
	sshDeploymentActivate   sshDeploymentAction = "activate"
	sshDeploymentCandidates sshDeploymentAction = "candidates"
)

type sshRolloutInput struct {
	Hooks             *shop.EnvironmentSSHDeploymentHooks `json:"hooks,omitempty"`
	Coordinated       bool                                `json:"coordinated,omitempty"`
	Follower          bool                                `json:"follower,omitempty"`
	Action            sshDeploymentAction                 `json:"action,omitempty"`
	Root              string                              `json:"root"`
	Current           string                              `json:"current,omitempty"`
	Reference         string                              `json:"reference"`
	Release           string                              `json:"release"`
	Deployment        string                              `json:"deployment"`
	Archive           string                              `json:"archive,omitempty"`
	SHA256            string                              `json:"sha256,omitempty"`
	Size              int64                               `json:"size,omitempty"`
	PHP               string                              `json:"php,omitempty"`
	PHPArgs           []string                            `json:"php_args,omitempty"`
	SharedFiles       []string                            `json:"shared_files"`
	SharedDirectories []string                            `json:"shared_directories"`
	Cachetool         *sshCachetoolInput                  `json:"cachetool,omitempty"`
	HTTPUser          string                              `json:"http_user,omitempty"`
	ProbePHPHost      bool                                `json:"probe_php_host,omitempty"`
}

// rolloutInput applies the resolved host configuration to a deploy payload.
func (s *SSH) rolloutInput(input sshRolloutInput) sshRolloutInput {
	if s.env != nil && s.env.SSH != nil {
		config := s.env.SSH
		input.HTTPUser = config.HTTPUser
		if input.Action != sshDeploymentCandidates {
			input.Hooks = config.Hooks
			input.PHP = config.PHPBinary
			input.PHPArgs = config.PHPArgs
		}
	}
	return input
}

// RolloutDeployment prepares a release and atomically switches current.
func (s *SSH) RolloutDeployment(ctx context.Context, artifact deployment.Deployment, output io.Writer) (result deployment.Rollout, err error) {
	archive := resolveDeploymentArchive(s.root, artifact.Reference)
	return s.rolloutArchive(ctx, artifact, archive, output)
}

// rolloutArchive retains the deployment identity independently of its local path.
func (s *SSH) rolloutArchive(ctx context.Context, artifact deployment.Deployment, archive string, output io.Writer) (result deployment.Rollout, err error) {
	root, err := s.deploymentRoot()
	if err != nil {
		return result, err
	}
	cachetool, err := s.cachetoolInput()
	if err != nil {
		return result, err
	}
	var sshConfig *shop.EnvironmentSSHConfig
	if s.env != nil {
		sshConfig = s.env.SSH
	}
	sharedFiles, sharedDirectories, err := sshConfig.SharedPaths()
	if err != nil {
		return result, err
	}
	if artifact.Reference == "" {
		return result, errors.New("deployment archive reference must not be empty")
	}
	if archive == "" {
		return result, errors.New("deployment archive path must not be empty")
	}
	release, err := sshDeploymentReleaseName(artifact.Reference)
	if err != nil {
		return result, err
	}
	archivePath, err := filepath.Abs(archive)
	if err != nil {
		return result, err
	}
	file, err := os.Open(archivePath)
	if err != nil {
		return result, fmt.Errorf("open deployment archive: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() {
		return result, errors.New("deployment archive must be a regular file")
	}
	if err := s.requireInitialized(ctx); err != nil {
		return result, err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, archiver.ContextReader(ctx, file)); err != nil {
		return result, fmt.Errorf("read deployment archive: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return result, err
	}
	input := sshRolloutInput{
		Action: sshDeploymentRollout,
		Root:   root, Current: s.activeLinkName(), Reference: time.Now().UTC().Format("20060102T150405Z") + "-" + rand.Text(),
		Release: release, Deployment: artifact.Reference, Archive: archivePath,
		SHA256: hex.EncodeToString(hash.Sum(nil)), Size: info.Size(),
		SharedFiles: sharedFiles, SharedDirectories: sharedDirectories,
		Cachetool:    cachetool,
		ProbePHPHost: cachetool == nil,
	}
	return s.runSSHDeployment(ctx, file, input, output)
}

func sshDeploymentReleaseName(reference string) (string, error) {
	name := strings.TrimSuffix(path.Base(strings.ReplaceAll(reference, "\\", "/")), ".tar.gz")
	if !sshReleaseNamePattern.MatchString(name) {
		return "", fmt.Errorf("invalid deployment name %q: use 1-128 ASCII letters, digits, dots, hyphens or underscores, starting with a letter or digit", name)
	}
	return name, nil
}

type sshDeploymentListInput struct {
	Root    string `json:"root"`
	Current string `json:"current"`
}

// ListRollouts returns successful retained releases in newest-first order.
func (s *SSH) ListRollouts(ctx context.Context) ([]deployment.Rollout, error) {
	root, err := s.deploymentRoot()
	if err != nil {
		return nil, err
	}
	output, err := s.deploymentCommandOutput(ctx, "list", sshDeploymentListInput{Root: root, Current: s.activeLinkName()})
	if err != nil {
		return nil, fmt.Errorf("list SSH rollouts: %w", err)
	}
	var rollouts []deployment.Rollout
	if err := json.Unmarshal(output, &rollouts); err != nil {
		return nil, fmt.Errorf("decode SSH rollouts: %w", err)
	}
	for i := range rollouts {
		reference := rollouts[i].Deployment.Reference
		if strings.HasSuffix(reference, ".tar.gz") {
			// Metadata may contain archive paths from a different checkout or OS.
			rollouts[i].Deployment.Name = strings.TrimSuffix(path.Base(strings.ReplaceAll(reference, "\\", "/")), ".tar.gz")
		}
	}
	return rollouts, nil
}

func (s *SSH) runSSHDeployment(ctx context.Context, archive io.Reader, input sshRolloutInput, output io.Writer) (deployment.Rollout, error) {
	if output == nil {
		output = io.Discard
	}
	output = &synchronizedWriter{output: output}
	// current may not exist yet.
	session, err := s.openDeploymentSession(ctx, input, output, true)
	if err != nil {
		return deployment.Rollout{}, err
	}
	protocolErr := session.runSingle(ctx, archive)
	// EOF aborts any activation the client did not authorize.
	if err := errors.Join(ctx.Err(), protocolErr, session.close()); err != nil {
		if errors.Is(err, errSSHPreparationCanceled) {
			return deployment.Rollout{}, fmt.Errorf("cannot complete SSH rollout %s: %w", input.Reference, err)
		}
		current := input.Current
		if current == "" {
			current = "current"
		}
		return deployment.Rollout{}, fmt.Errorf("cannot complete SSH rollout %s; if activation was interrupted, inspect %s before retrying: %w", input.Reference, path.Join(input.Root, current), err)
	}
	return session.result, nil
}
