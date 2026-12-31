package orchestration_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
)

var discard = executor.Options{Stdout: io.Discard, Stderr: io.Discard}

// runWrapped runs the CLI with args on a fake runtime that exits with
// exitCode, and returns the command the runtime got.
func runWrapped(t *testing.T, args []string, exitCode int, streams executor.Options) (runtime.Command, int, error) {
	t.Helper()

	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{ExitCode: exitCode} })

	code, err := orchestration.RunWrappedCLI(t.Context(), executor.New(fake), "/workspace", args, streams)

	started := slices.Concat(fake.Started("shopware-cli"), fake.Started("sh"))
	require.Len(t, started, 1)

	return started[0], code, err
}

func TestWrappedCLIGetsTheArgumentsInTheWorkingDirectory(t *testing.T) {
	command, code, err := runWrapped(t, []string{"extension", "validate", "--format=json", "--", "./ext"}, 0, discard)

	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Equal(t, "shopware-cli", command.Name)
	assert.Equal(t, []string{"--no-ai-hint", "extension", "validate", "--format=json", "--", "./ext"}, command.Args)
	assert.Equal(t, "/workspace", command.Dir)
}

func TestWrappedCLIGetsNoRuntimeSelection(t *testing.T) {
	for name, args := range map[string][]string{
		"separate value":  {"project", "validate", "--runtime", "docker", "--format=json", "--", "--runtime"},
		"attached value":  {"project", "validate", "--runtime=docker", "--format=json", "--", "--runtime"},
		"repeated flag":   {"project", "--runtime=local", "validate", "--format=json", "--runtime", "docker", "--", "--runtime"},
		"flag at the end": {"project", "validate", "--format=json", "--", "--runtime"},
	} {
		t.Run(name, func(t *testing.T) {
			command, _, err := runWrapped(t, args, 0, discard)

			require.NoError(t, err)
			assert.Equal(t, []string{"--no-ai-hint", "project", "validate", "--format=json", "--", "--runtime"}, command.Args)
		})
	}
}

func TestWrappedCLIMergesItsOutputWhenBothStreamsEndInOneFile(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "output"))
	require.NoError(t, err)

	defer func() { _ = file.Close() }()

	command, _, err := runWrapped(t, []string{"extension", "validate"}, 0, executor.Options{Stdout: file, Stderr: file})

	require.NoError(t, err)
	assert.Equal(t, "sh", command.Name)
	assert.Equal(t, []string{"shopware-cli", "--no-ai-hint", "extension", "validate"}, command.Args[len(command.Args)-4:])
}

func TestWrappedCLIReturnsItsExitCodeWithoutAnError(t *testing.T) {
	_, code, err := runWrapped(t, nil, 137, discard)

	require.NoError(t, err)
	assert.Equal(t, 137, code)
}

// failingRuntime cannot start a command.
type failingRuntime struct{ err error }

func (r failingRuntime) Start(ctx context.Context, _ runtime.Command, _ runtime.Options) (runtime.Process, error) {
	return nil, errors.Join(errors.New("cannot start"), r.err, ctx.Err())
}

func TestWrappedCLIThatCannotStartIsAnError(t *testing.T) {
	cause := errors.New("no such image")

	_, err := orchestration.RunWrappedCLI(t.Context(), executor.New(failingRuntime{err: cause}), "/workspace", nil, discard)

	assert.ErrorIs(t, err, cause)
}

func TestWrappedCLICancelledBeforeItStartsReturnsTheCause(t *testing.T) {
	cause := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)

	_, err := orchestration.RunWrappedCLI(ctx, executor.New(failingRuntime{}), "/workspace", nil, discard)

	assert.Equal(t, cause, err)
}

func TestWrappedCLICancelledWhileItRunsReturnsTheCause(t *testing.T) {
	cause := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)

	_, err := orchestration.RunWrappedCLI(ctx, executor.New(brokenRuntime{err: context.Canceled}), "/workspace", nil, discard)

	assert.Equal(t, cause, err)
}

// brokenProcess ran its command but the runtime could not complete the run.
type brokenProcess struct{ err error }

func (p brokenProcess) Wait() (runtime.Result, error) { return runtime.Result{}, p.err }
func (brokenProcess) Stop(context.Context) error      { return nil }
func (brokenProcess) Kill(context.Context) error      { return nil }

type brokenRuntime struct{ err error }

func (r brokenRuntime) Start(context.Context, runtime.Command, runtime.Options) (runtime.Process, error) {
	return brokenProcess(r), nil
}

func TestWrappedCLIWhoseRunCannotBeCompletedIsAnError(t *testing.T) {
	cause := errors.New("cannot remove container")

	_, err := orchestration.RunWrappedCLI(t.Context(), executor.New(brokenRuntime{err: cause}), "/workspace", nil, discard)

	assert.ErrorIs(t, err, cause)
}
