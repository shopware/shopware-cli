package docker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
)

func TestMissingEngineClientKeepsItsCause(t *testing.T) {
	missing := errors.New("executable file not found")
	host := &fakeHost{
		replies: map[string]reply{"image": {
			startErr: missing,
		}},
	}

	_, err := docker.New(host, docker.Options{
		Image: "tools:1",
	}).Start(t.Context(), runtime.Command{
		Name: "true",
	}, runtime.Options{})

	require.ErrorIs(t, err, missing)
	assert.Empty(t, host.called("pull"), "a client that cannot start is not a missing image")
}

func TestEngineThatDoesNotAnswerIsNotTheCallersDeadline(t *testing.T) {
	docker.SetEngineTimeout(t, 20*time.Millisecond)

	host := &fakeHost{
		replies: map[string]reply{"create": {
			block: true,
		}},
	}

	_, err := docker.New(host, docker.Options{
		Image: "tools:1",
	}).Start(t.Context(), runtime.Command{
		Name: "true",
	}, runtime.Options{})

	require.Error(t, err)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	assert.NotEmpty(t, host.called("rm"), "the container the engine may still create is removed")
}

func TestEngineThatDoesNotAnswerAnImageInspectionFailsTheCommand(t *testing.T) {
	docker.SetEngineTimeout(t, 20*time.Millisecond)

	host := &fakeHost{
		replies: map[string]reply{"image": {
			block: true,
		}},
	}

	_, err := docker.New(host, docker.Options{
		Image: "tools:1",
	}).Start(t.Context(), runtime.Command{
		Name: "true",
	}, runtime.Options{})

	require.Error(t, err)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	assert.Empty(t, host.called("pull"), "an engine that does not answer is not a missing image")
	assert.Empty(t, host.called("create"))
}

func TestEngineThatDoesNotAnswerTheLeftoverRemovalDoesNotBlockTheCommand(t *testing.T) {
	docker.SetEngineTimeout(t, 20*time.Millisecond)
	docker.ResetOrphanSweep(t)

	host := &fakeHost{
		replies: map[string]reply{"container": {
			block: true,
		}},
	}

	result, err := run(t, host, docker.Options{
		Image: "tools:1",
	}, runtime.Command{
		Name: "true",
	}, runtime.Options{})

	require.NoError(t, err)
	assert.Zero(t, result.ExitCode)
}
