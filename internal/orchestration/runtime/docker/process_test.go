package docker_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
)

func TestContainerIsRemovedAfterCompletion(t *testing.T) {
	host := &fakeHost{}

	_, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "true"}, runtime.Options{})

	require.NoError(t, err)
	removed := host.called("rm")
	require.Len(t, removed, 1)
	assert.Equal(t, []string{"rm", "--force", "--volumes", containerID}, removed[0].args)
}

func TestContainerIsRemovedWhenNobodyWaits(t *testing.T) {
	host := &fakeHost{}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

	require.NoError(t, err)
	assert.Eventually(t, func() bool { return len(host.called("rm")) == 1 }, 5*time.Second, 5*time.Millisecond)
}

func TestRepeatedAndConcurrentWaitObserveTheSameOutcome(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{"inspect": {stdout: "exited|3|\n"}}}

	process, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "false"}, runtime.Options{})
	require.NoError(t, err)

	outcomes := make(chan runtime.Result, 8)

	for range cap(outcomes) {
		go func() {
			result, _ := process.Wait()
			outcomes <- result
		}()
	}

	first, err := process.Wait()
	require.NoError(t, err)
	assert.Equal(t, 3, first.ExitCode)

	for range cap(outcomes) {
		assert.Equal(t, first, <-outcomes)
	}

	assert.Len(t, host.called("rm"), 1)
}

func TestCancellationAsksTheCommandToTerminateFirst(t *testing.T) {
	ended := make(chan struct{})
	host := &fakeHost{
		replies:      map[string]reply{"start": {block: true}, "inspect": {stdout: "exited|143|\n"}},
		onCall:       map[string]func(){"kill": func() { close(ended) }},
		commandEnded: ended,
	}
	ctx, cancel := context.WithCancel(t.Context())

	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(ctx, runtime.Command{Name: "sleep"}, runtime.Options{})
	require.NoError(t, err)
	cancel()
	result, err := process.Wait()

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 143, result.ExitCode, "a command that ended by itself keeps its exit code")
	signals := host.called("kill")
	require.Len(t, signals, 1)
	assert.Equal(t, []string{"kill", "--signal", "SIGTERM", containerID}, signals[0].args)
	assert.False(t, signals[0].cancelled, "the request must not inherit the cancellation")
	assert.Len(t, host.called("rm"), 1)
}

func TestCancellationRemovesContainer(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{"start": {block: true}}}
	ctx, cancel := context.WithCancel(t.Context())

	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(ctx, runtime.Command{Name: "sleep"}, runtime.Options{GracePeriod: 100 * time.Millisecond})
	require.NoError(t, err)
	cancel()
	result, err := process.Wait()

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, -1, result.ExitCode)
	removed := host.called("rm")
	require.Len(t, removed, 1)
	assert.False(t, removed[0].cancelled, "removal must not inherit the cancellation")
	assert.Empty(t, host.called("inspect"), "a command ended after its grace period has no exit code to read")

	signals := host.called("kill")
	require.Len(t, signals, 2)
	assert.Equal(t, "SIGTERM", signals[0].args[2])
	assert.Equal(t, "SIGKILL", signals[1].args[2])
}

func TestCancellationWithoutAGracePeriodKillsAtOnce(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{"start": {block: true}}}
	ctx, cancel := context.WithCancel(t.Context())

	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(ctx, runtime.Command{Name: "sleep"}, runtime.Options{GracePeriod: -1})
	require.NoError(t, err)
	cancel()
	result, err := process.Wait()

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, -1, result.ExitCode)
	signals := host.called("kill")
	require.Len(t, signals, 1)
	assert.Equal(t, "SIGKILL", signals[0].args[2])
	assert.Len(t, host.called("rm"), 1)
}

func TestCancellationEndsTheClientOfAnEngineThatHangs(t *testing.T) {
	docker.SetEngineTimeout(t, 100*time.Millisecond)

	host := &fakeHost{replies: map[string]reply{"start": {block: true}, "kill": {block: true}}}
	ctx, cancel := context.WithCancel(t.Context())

	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(ctx, runtime.Command{Name: "sleep"}, runtime.Options{GracePeriod: 20 * time.Millisecond})
	require.NoError(t, err)
	cancel()

	waited := make(chan error, 1)
	go func() {
		_, err := process.Wait()
		waited <- err
	}()

	select {
	case err := <-waited:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		require.Fail(t, "Wait must return although the engine never answered the kill")
	}
}

func TestExitCodeIsKeptWhenContextEndsAfterTheCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	host := &fakeHost{
		replies: map[string]reply{"inspect": {stdout: "exited|3|\n"}},
		onCall:  map[string]func(){"inspect": cancel},
	}

	process, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(ctx, runtime.Command{Name: "true"}, runtime.Options{})
	require.NoError(t, err)
	result, err := process.Wait()

	require.NoError(t, err)
	assert.Equal(t, 3, result.ExitCode, "an unknown exit code without an error would look like a workload exit")
}

func TestRemovalFailureIsReported(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{
		"inspect": {stdout: "exited|3|\n"},
		"rm":      {exitCode: 1, stderr: "engine is gone"},
	}}

	result, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorContains(t, err, "engine is gone")
	assert.Equal(t, 3, result.ExitCode, "the result keeps the available data")
}

func TestStopAndKillSignalRunningContainer(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{"start": {block: true}}}
	ctx, cancel := context.WithCancel(t.Context())
	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(ctx, runtime.Command{Name: "sleep"}, killAtOnce)
	require.NoError(t, err)

	require.NoError(t, process.Stop(t.Context()))
	require.NoError(t, process.Kill(t.Context()))

	signals := host.called("kill")
	require.Len(t, signals, 2)
	assert.Equal(t, []string{"kill", "--signal", "SIGTERM", containerID}, signals[0].args)
	assert.Equal(t, []string{"kill", "--signal", "SIGKILL", containerID}, signals[1].args)

	cancel()
	_, _ = process.Wait()
	sent := len(host.called("kill"))

	require.NoError(t, process.Kill(t.Context()))
	assert.Len(t, host.called("kill"), sent, "a completed command is not signalled")
}

func TestSignalWithDoneContextSendsNothing(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{"start": {block: true}}}
	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(t.Context(), runtime.Command{Name: "sleep"}, killAtOnce)
	require.NoError(t, err)
	reapAtEnd(t, func() {}, process)
	done, cancel := context.WithCancel(t.Context())
	cancel()

	require.ErrorIs(t, process.Stop(done), context.Canceled)
	require.ErrorIs(t, process.Kill(done), context.Canceled)

	assert.Empty(t, host.called("kill"))
}

func TestSignalOutsideTheRunningWindow(t *testing.T) {
	refused := reply{exitCode: 1, stderr: "container is not running"}

	for name, tc := range map[string]struct {
		kills   []reply
		state   reply
		signals int
		failure bool
	}{
		"exited container counts as signalled":                {kills: []reply{refused}, state: reply{stdout: "exited\n"}, signals: 1},
		"stopped container counts as signalled":               {kills: []reply{refused}, state: reply{stdout: "stopped\n"}, signals: 1},
		"initialized container is signalled later":            {kills: []reply{refused, refused, {}}, state: reply{stdout: "initialized\n"}, signals: 3},
		"created container is signalled later":                {kills: []reply{refused, refused, {}}, state: reply{stdout: "created\n"}, signals: 3},
		"container that started meanwhile is signalled again": {kills: []reply{refused, {}}, state: reply{stdout: "running\n"}, signals: 2},
		"running container that refuses twice reports it":     {kills: []reply{refused}, state: reply{stdout: "running\n"}, signals: 2, failure: true},
		"another state reports the refusal":                   {kills: []reply{refused}, state: reply{stdout: "paused\n"}, signals: 1, failure: true},
		"unreadable state reports the refusal":                {kills: []reply{refused}, state: reply{exitCode: 1, stderr: "engine is gone"}, signals: 1, failure: true},
	} {
		t.Run(name, func(t *testing.T) {
			host := &fakeHost{
				replies:   map[string]reply{"start": {block: true}, "inspect": tc.state},
				sequences: map[string][]reply{"kill": tc.kills},
			}
			ctx, cancel := context.WithCancel(t.Context())
			process, err := docker.New(host, docker.Options{Image: "tools:1"}).
				Start(ctx, runtime.Command{Name: "sleep"}, killAtOnce)
			require.NoError(t, err)
			reapAtEnd(t, cancel, process)

			err = process.Kill(t.Context())

			if tc.failure {
				require.ErrorContains(t, err, "container is not running")
			} else {
				require.NoError(t, err)
			}
			assert.Len(t, host.called("kill"), tc.signals)
		})
	}
}

func TestSignalForCommandThatEndedMeanwhileIsNoFailure(t *testing.T) {
	// The command ends while the signal is in flight. Its container is removed
	// before the refusal is handled, so the state can no longer be read.
	ended, removed := make(chan struct{}), make(chan struct{})
	host := &fakeHost{
		replies: map[string]reply{
			"start":   {block: true},
			"kill":    {exitCode: 1, stderr: "container is not running"},
			"inspect": {exitCode: 1, stderr: "no such container"},
		},
		onCall: map[string]func(){
			"kill": func() { close(ended) },
			"rm":   func() { close(removed) },
		},
		onStateRead:  func() { <-removed },
		commandEnded: ended,
	}
	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(t.Context(), runtime.Command{Name: "sleep"}, runtime.Options{})
	require.NoError(t, err)
	reapAtEnd(t, func() {}, process)

	err = process.Kill(t.Context())

	require.NoError(t, err)
}

func TestSignalGivesUpOnAContainerThatNeverRuns(t *testing.T) {
	docker.SetSignalAttempts(t, 3)
	host := &fakeHost{replies: map[string]reply{
		"start":   {block: true},
		"kill":    {exitCode: 1, stderr: "container is not running"},
		"inspect": {stdout: "created\n"},
	}}
	ctx, cancel := context.WithCancel(t.Context())
	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(ctx, runtime.Command{Name: "sleep"}, killAtOnce)
	require.NoError(t, err)
	reapAtEnd(t, cancel, process)

	err = process.Kill(t.Context())

	require.ErrorContains(t, err, "container is not running")
	assert.Len(t, host.called("kill"), 3)
}

func TestSignalStopsWaitingForStartWithItsContext(t *testing.T) {
	// The cancellation at the end waits for the container too.
	docker.SetSignalAttempts(t, 6)

	host := &fakeHost{replies: map[string]reply{
		"start":   {block: true},
		"kill":    {exitCode: 1, stderr: "container is not running"},
		"inspect": {stdout: "created\n"},
	}}
	ctx, cancel := context.WithCancel(t.Context())
	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(ctx, runtime.Command{Name: "sleep"}, killAtOnce)
	require.NoError(t, err)
	reapAtEnd(t, cancel, process)
	signalCtx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()

	err = process.Kill(signalCtx)

	require.ErrorIs(t, err, context.DeadlineExceeded)
}
