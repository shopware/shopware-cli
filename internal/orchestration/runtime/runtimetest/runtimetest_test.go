package runtimetest_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
)

func TestRuntimeAnswersAndRecordsCommands(t *testing.T) {
	fake := runtimetest.New(func(command runtime.Command) runtimetest.Reply {
		if command.Name == "node" {
			return runtimetest.Reply{}
		}
		return runtimetest.Reply{Stdout: "out", Stderr: "err", ExitCode: 3}
	})
	runner := executor.New(fake)

	result, err := runner.Command("php", "-v").
		WithDir("/project").
		WithEnv(map[string]string{"KEY": "value"}).
		Run(t.Context(), executor.Options{Capture: executor.CaptureSeparate})

	var exit *runtime.ExitError
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 3, exit.Code)
	assert.Equal(t, "out", string(result.Output.Stdout))
	assert.Equal(t, "err", string(result.Output.Stderr))

	_, err = runner.Command("node", "one").Run(t.Context(), executor.Options{})
	require.NoError(t, err)
	_, err = runner.Command("node", "two").Run(t.Context(), executor.Options{})
	require.NoError(t, err)

	php := fake.Only(t, "php")
	assert.Equal(t, []string{"-v"}, php.Args)
	assert.Equal(t, "/project", php.Dir)
	assert.Equal(t, map[string]string{"KEY": "value"}, php.Env)

	node := fake.Started("node")
	require.Len(t, node, 2)
	assert.Equal(t, []string{"one"}, node[0].Args)
	assert.Equal(t, []string{"two"}, node[1].Args)
	assert.Empty(t, fake.Started("composer"))
}

func TestRuntimeStartsOnlyListedExecutables(t *testing.T) {
	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })
	fake.Executables = []string{"php"}

	_, err := fake.Start(t.Context(), runtime.Command{Name: "phpstan"}, runtime.Options{})

	require.ErrorIs(t, err, exec.ErrNotFound)
	assert.Empty(t, fake.Started("phpstan"))
}

func TestRuntimeStartsNothingOnDoneContext(t *testing.T) {
	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := fake.Start(ctx, runtime.Command{Name: "php"}, runtime.Options{})

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, fake.Started("php"))
}

type rejectingWriter struct{ err error }

func (w rejectingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRuntimeReportsRejectedOutput(t *testing.T) {
	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply {
		return runtimetest.Reply{Stdout: "out", ExitCode: 3}
	})
	rejected := errors.New("stream is closed")

	process, err := fake.Start(t.Context(), runtime.Command{Name: "php"}, runtime.Options{Stdout: rejectingWriter{err: rejected}})
	require.NoError(t, err)

	result, err := process.Wait()
	require.ErrorIs(t, err, rejected)
	assert.Equal(t, 3, result.ExitCode)
}

func TestRuntimeLeavesStreamsUntouchedWithoutOutput(t *testing.T) {
	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })
	rejecting := rejectingWriter{err: errors.New("stream is closed")}

	process, err := fake.Start(t.Context(), runtime.Command{Name: "php"}, runtime.Options{Stdout: rejecting, Stderr: rejecting})
	require.NoError(t, err)

	_, err = process.Wait()
	require.NoError(t, err)
}

func TestRuntimeStartAndWaitErrors(t *testing.T) {
	startErr := errors.New("cannot launch")
	waitErr := errors.New("broken transport")
	fake := runtimetest.New(func(cmd runtime.Command) runtimetest.Reply {
		if cmd.Name == "broken" {
			return runtimetest.Reply{StartErr: startErr}
		}
		return runtimetest.Reply{ExitCode: -1, Err: waitErr}
	})

	_, err := fake.Start(t.Context(), runtime.Command{Name: "broken"}, runtime.Options{})
	require.ErrorIs(t, err, startErr)
	assert.Len(t, fake.Started("broken"), 1)

	proc, err := fake.Start(t.Context(), runtime.Command{Name: "flaky"}, runtime.Options{})
	require.NoError(t, err)
	result, err := proc.Wait()
	require.ErrorIs(t, err, waitErr)
	assert.Equal(t, -1, result.ExitCode)
}

func TestRuntimeStreamHandlesInteractiveIO(t *testing.T) {
	fake := runtimetest.NewStream(func(_ context.Context, _ runtime.Command, opts runtime.Options) (runtime.Process, error) {
		done := make(chan error, 1)
		go func() {
			data, err := io.ReadAll(opts.Stdin)
			if err == nil && opts.Stdout != nil {
				_, err = opts.Stdout.Write(bytes.ToUpper(data))
			}
			done <- err
		}()
		return runtimetest.NewProcess(func() (runtime.Result, error) {
			return runtime.Result{ExitCode: 0}, <-done
		}), nil
	})

	var stdout bytes.Buffer
	proc, err := fake.Start(t.Context(), runtime.Command{Name: "php", Args: []string{"-r", "echo"}}, runtime.Options{
		Stdin:  strings.NewReader("hello"),
		Stdout: &stdout,
	})
	require.NoError(t, err)

	res, err := proc.Wait()
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.Equal(t, "HELLO", stdout.String())
	assert.Equal(t, []string{"-r", "echo"}, fake.Only(t, "php").Args)
}
