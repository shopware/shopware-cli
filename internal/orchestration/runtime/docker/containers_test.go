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

func TestCancellationDuringCreateRemovesContainer(t *testing.T) {
	// The engine finishes creating a container even when its client is gone.
	ctx, cancel := context.WithCancel(t.Context())
	host := &fakeHost{onCall: map[string]func(){"create": cancel}}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(ctx, runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, host.called("create")[0].cancelled, "creation must complete to learn the container")
	assert.Len(t, host.called("rm"), 1)
	assert.Empty(t, host.called("start"))
}

func TestCancellationIsReportedWhenTheEngineDoesNotAnswerEither(t *testing.T) {
	docker.SetEngineTimeout(t, 20*time.Millisecond)

	ctx, cancel := context.WithCancel(t.Context())
	host := &fakeHost{
		replies: map[string]reply{"create": {block: true}},
		onCall:  map[string]func(){"create": cancel},
	}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(ctx, runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorIs(t, err, context.Canceled)
}

func TestFailedCreateCarriesTheEngineMessage(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{"create": {exitCode: 125, stderr: "invalid mount config"}}}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorContains(t, err, "invalid mount config")
	assert.Empty(t, host.called("start"))
}

func TestFailedCreateRemovesWhatTheEngineMayHaveCreated(t *testing.T) {
	// The client can fail although the engine created the container. Only the
	// name identifies it then.
	host := &fakeHost{replies: map[string]reply{
		"create": {exitCode: 1, stderr: "client lost the connection"},
		"rm":     {exitCode: 1, stderr: "engine is gone"},
	}}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorContains(t, err, "client lost the connection")
	assert.NotContains(t, err.Error(), "engine is gone", "a failed removal must not hide the cause")
	removed := host.called("rm")
	require.Len(t, removed, 1)
	assert.Equal(t, nameOf(host.called("create")[0].args), removed[0].args[len(removed[0].args)-1])
	assert.False(t, removed[0].cancelled)
}

func TestContainerNamesAreUnique(t *testing.T) {
	host := &fakeHost{}
	engineRuntime := docker.New(host, docker.Options{Image: "tools:1"})

	for range 2 {
		process, err := engineRuntime.Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})
		require.NoError(t, err)
		_, err = process.Wait()
		require.NoError(t, err)
	}

	created := host.called("create")
	require.Len(t, created, 2)
	assert.NotEqual(t, nameOf(created[0].args), nameOf(created[1].args))
}

func TestExitCodeIsTheOneTheEngineRecorded(t *testing.T) {
	// The attached client reports its own failure with exit code 1 as well, so
	// only the recorded state tells a workload exit from a client failure.
	host := &fakeHost{replies: map[string]reply{
		"start":   {exitCode: 1},
		"inspect": {stdout: "exited|7|\n"},
	}}

	result, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "false"}, runtime.Options{})

	require.NoError(t, err, "a runtime reports the workload's exit only through the exit code")
	assert.Equal(t, 7, result.ExitCode)
	assert.Empty(t, result.Signal)
}

func TestExitCodeOfAContainerTheEngineHasNotCleanedUpYet(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{"inspect": {stdout: "stopped|7|\n"}}}

	result, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "false"}, runtime.Options{})

	require.NoError(t, err)
	assert.Equal(t, 7, result.ExitCode)
}

func TestCommandThatNeverRanIsARuntimeFailure(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{
		"start":   {exitCode: 1},
		"inspect": {stdout: "created|127|exec failed\n"},
	}}

	result, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "missing"}, runtime.Options{})

	require.ErrorContains(t, err, "exec failed")
	assert.Equal(t, -1, result.ExitCode)
	assert.Len(t, host.called("rm"), 1)
}

func TestLeftoverContainersAreRemovedOncePerProcess(t *testing.T) {
	docker.ResetOrphanSweep(t)

	host := &fakeHost{}

	for range 2 {
		// Every command uses its own runtime, as separate workflows would.
		process, err := docker.New(host, docker.Options{Image: "tools:1"}).
			Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})
		require.NoError(t, err)

		_, err = process.Wait()
		require.NoError(t, err)
	}

	sweeps := host.called("container")
	require.Len(t, sweeps, 1)
	assert.Equal(t, []string{
		"container", "prune", "--force",
		"--filter", "label=com.shopware-cli.role=command", "--filter", "until=12h",
	}, sweeps[0].args)
}

func TestFailedLeftoverRemovalIsTriedAgain(t *testing.T) {
	docker.ResetOrphanSweep(t)

	// The first removal never reaches the engine.
	host := &fakeHost{sequences: map[string][]reply{"container": {{startErr: errors.New("client is gone")}, {}}}}

	for range 3 {
		_, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "true"}, runtime.Options{})
		require.NoError(t, err)
	}

	assert.Len(t, host.called("container"), 2, "the removal is repeated until it reached the engine")
}

func TestRefusedLeftoverRemovalIsNotRepeated(t *testing.T) {
	docker.ResetOrphanSweep(t)

	host := &fakeHost{replies: map[string]reply{"container": {exitCode: 1, stderr: "prune is not allowed"}}}

	for range 2 {
		_, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "true"}, runtime.Options{})
		require.NoError(t, err, "leftovers do not affect a command")
	}

	assert.Len(t, host.called("container"), 1)
}
