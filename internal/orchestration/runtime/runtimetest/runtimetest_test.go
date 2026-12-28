package runtimetest_test

import (
	"context"
	"errors"
	"os/exec"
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
		return runtimetest.Reply{
			Stdout:   "out",
			Stderr:   "err",
			ExitCode: 3,
		}
	})
	runner := executor.New(fake)

	result, err := runner.Command("php", "-v").
		WithDir("/project").
		WithEnv(map[string]string{"KEY": "value"}).
		Run(t.Context(), executor.Options{
			Capture: executor.CaptureSeparate,
		})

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

	_, err := fake.Start(t.Context(), runtime.Command{
		Name: "phpstan",
	}, runtime.Options{})

	require.ErrorIs(t, err, exec.ErrNotFound)
	assert.Empty(t, fake.Started("phpstan"))
}

func TestRuntimeStartsNothingOnDoneContext(t *testing.T) {
	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := fake.Start(ctx, runtime.Command{
		Name: "php",
	}, runtime.Options{})

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, fake.Started("php"))
}

type rejectingWriter struct{ err error }

func (w rejectingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRuntimeReportsRejectedOutput(t *testing.T) {
	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply {
		return runtimetest.Reply{
			Stdout:   "out",
			ExitCode: 3,
		}
	})
	rejected := errors.New("stream is closed")

	process, err := fake.Start(t.Context(), runtime.Command{
		Name: "php",
	}, runtime.Options{
		Stdout: rejectingWriter{
			err: rejected,
		},
	})
	require.NoError(t, err)

	result, err := process.Wait()
	require.ErrorIs(t, err, rejected)
	assert.Equal(t, 3, result.ExitCode)
}

func TestRuntimeLeavesStreamsUntouchedWithoutOutput(t *testing.T) {
	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })
	rejecting := rejectingWriter{
		err: errors.New("stream is closed"),
	}

	process, err := fake.Start(t.Context(), runtime.Command{
		Name: "php",
	}, runtime.Options{
		Stdout: rejecting,
		Stderr: rejecting,
	})
	require.NoError(t, err)

	_, err = process.Wait()
	require.NoError(t, err)
}
