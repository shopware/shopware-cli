//go:build unix

package local_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
)

// markerWriter signals when a child has reached an observable execution point.
type markerWriter struct {
	mu     sync.Mutex
	output bytes.Buffer
	marker string
	ready  chan struct{}
	once   sync.Once
}

func newMarkerWriter(marker string) *markerWriter {
	return &markerWriter{marker: marker, ready: make(chan struct{})}
}

func (w *markerWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	n, err := w.output.Write(data)
	if strings.Contains(w.output.String(), w.marker) {
		w.once.Do(func() { close(w.ready) })
	}

	return n, err
}

func (w *markerWriter) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.output.String()
}

// gatedInput blocks every Read until it is released.
type gatedInput struct {
	entered chan struct{}
	release chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func newGatedInput() (*gatedInput, func()) {
	input := &gatedInput{entered: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
	return input, sync.OnceFunc(func() { close(input.release) })
}

func (r *gatedInput) Read([]byte) (int, error) {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return 0, io.EOF
}

func (r *gatedInput) Close() error { close(r.closed); return nil }

// blockedOutput blocks every Write until it is released.
type blockedOutput struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newBlockedOutput() (*blockedOutput, func()) {
	output := &blockedOutput{entered: make(chan struct{}), release: make(chan struct{})}
	return output, sync.OnceFunc(func() { close(output.release) })
}

func (w *blockedOutput) Write(data []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return len(data), nil
}

type outcome[R any] struct {
	result R
	err    error
}

// waitAsync calls wait in a goroutine, so a test can check that it blocks.
func waitAsync[R any](wait func() (R, error)) <-chan outcome[R] {
	waited := make(chan outcome[R], 1)
	go func() {
		result, err := wait()
		waited <- outcome[R]{result: result, err: err}
	}()

	return waited
}

func startShell(t *testing.T, script string, output io.Writer) runtime.Process {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)

	command := runtime.Command{Name: "sh", Args: []string{"-c", script}}
	process, err := local.New().Start(ctx, command, runtime.Options{Stdout: output})
	require.NoError(t, err)
	t.Cleanup(func() { cancel(); _, _ = process.Wait() })

	return process
}

func awaitMarker(t *testing.T, writer *markerWriter) {
	t.Helper()
	select {
	case <-writer.ready:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not reach its marker")
	}
}

// awaitReaped waits until the runtime has reaped the leader. The script must
// print its PID first, followed by the writer's marker.
func awaitReaped(t *testing.T, leader *markerWriter) {
	t.Helper()
	awaitMarker(t, leader)
	pid, err := strconv.Atoi(strings.Fields(leader.text())[0])
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}, 5*time.Second, time.Millisecond, "leader was not reaped")
}

// heldOutput gives the command an output pipe that its worker inherits.
var heldOutput = runtime.Options{Stdout: io.Discard}

// startConnectedWorker launches a real descendant and waits for its IPC handshake.
// The script starts the worker with "$@". Closing the accepted connection
// releases the worker even if group killing fails.
func startConnectedWorker(
	t *testing.T,
	script string,
	options runtime.Options,
) (runtime.Process, *net.TCPConn, context.CancelFunc) {
	t.Helper()

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))

	executable, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)

	command := runtime.Command{
		Name: "sh",
		Args: []string{"-c", script, "worker-shell", executable, "-test.run=^TestUnixWorkerProcess$"},
		Env: map[string]string{
			"SHOPWARE_CLI_TEST_UNIX_WORKER":    "1",
			"SHOPWARE_CLI_TEST_WORKER_ADDRESS": listener.Addr().String(),
			"GORACE":                           "atexit_sleep_ms=0",
		},
	}

	process, err := local.New().Start(ctx, command, options)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close(); cancel(); _, _ = process.Wait() })

	connection, err := listener.AcceptTCP()
	require.NoError(t, err)
	// Registered after process cleanup so LIFO cleanup releases the worker first.
	t.Cleanup(func() { _ = connection.Close() })

	require.NoError(t, connection.SetReadDeadline(time.Now().Add(5*time.Second)))
	ready := make([]byte, len("ready"))
	_, err = io.ReadFull(connection, ready)
	require.NoError(t, err)
	require.Equal(t, "ready", string(ready))

	return process, connection, cancel
}

// TestUnixWorkerProcess holds a connection until it is killed or its test owner
// closes the connection. This makes cleanup independent of runtime signaling.
func TestUnixWorkerProcess(t *testing.T) {
	if os.Getenv("SHOPWARE_CLI_TEST_UNIX_WORKER") != "1" {
		return
	}

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	connection, err := dialer.DialContext(t.Context(), "tcp4", os.Getenv("SHOPWARE_CLI_TEST_WORKER_ADDRESS"))
	require.NoError(t, err)
	defer func() { _ = connection.Close() }()

	_, err = io.WriteString(connection, "ready")
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, connection)
	require.NoError(t, err)
}

func TestCancellationStopsWorkerGroup(t *testing.T) {
	process, worker, cancel := startConnectedWorker(t, `"$@" & wait`, heldOutput)
	cancel()

	// EOF on the connection proves the worker stopped, even if a broken runtime
	// merely closed its output pipes.
	require.NoError(t, worker.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err := worker.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF, "the worker must terminate with its process group")

	result, err := process.Wait()
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, runtime.ErrOutputDiscarded, "workers must release inherited stdout after group termination")
	assert.Equal(t, -1, result.ExitCode)
	assert.Equal(t, "SIGTERM", result.Signal)
}

// Scripts that print "ready" and then run until they are terminated.
const (
	cleansUpOnTerm = "trap 'printf cleaned; exit 0' TERM; printf ready; while :; do sleep 0.1; done"
	ignoresTerm    = "trap '' TERM; printf ready; while :; do sleep 0.1; done"
)

// startCancellable starts a shell script with a grace period and returns once
// it printed "ready".
func startCancellable(
	t *testing.T,
	script string,
	grace time.Duration,
) (runtime.Process, *markerWriter, context.CancelFunc) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	output := newMarkerWriter("ready")
	command := runtime.Command{Name: "sh", Args: []string{"-c", script}}
	process, err := local.New().Start(ctx, command, runtime.Options{Stdout: output, GracePeriod: grace})
	require.NoError(t, err)

	awaitMarker(t, output)

	return process, output, cancel
}

func TestCancellationLetsTheCommandCleanUp(t *testing.T) {
	process, output, cancel := startCancellable(t, cleansUpOnTerm, 0)
	cancel()

	result, err := process.Wait()
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 0, result.ExitCode)
	assert.Empty(t, result.Signal)
	assert.Contains(t, output.text(), "cleaned")
}

func TestCancellationKillsWhatIsLeftAfterTheGracePeriod(t *testing.T) {
	process, _, cancel := startCancellable(t, ignoresTerm, 300*time.Millisecond)
	cancelled := time.Now()
	cancel()

	result, err := process.Wait()
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "SIGKILL", result.Signal)
	waited := time.Since(cancelled)
	assert.GreaterOrEqual(t, waited, 300*time.Millisecond, "the command must get its grace period")
}

func TestCancellationWithoutAGracePeriodKillsAtOnce(t *testing.T) {
	process, output, cancel := startCancellable(t, cleansUpOnTerm, -1)
	cancel()

	result, err := process.Wait()
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "SIGKILL", result.Signal)
	assert.NotContains(t, output.text(), "cleaned")
}

// TestCancellationKillsAWorkerThatOnlyHoldsTheOutput cancels a command whose
// worker ignores the request and keeps the output open after the command
// exited. The output is given up before the grace period ends, and the worker
// must not survive that.
func TestCancellationKillsAWorkerThatOnlyHoldsTheOutput(t *testing.T) {
	local.SetWaitDelay(t, 200*time.Millisecond)

	script := `(trap '' TERM; sh -c 'printf "%s ready" $PPID'; while :; do sleep 0.1; done) & wait`
	process, output, cancel := startCancellable(t, script, time.Minute)
	cancel()

	_, err := process.Wait()
	require.ErrorIs(t, err, context.Canceled)

	worker, err := strconv.Atoi(strings.Fields(output.text())[0])
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(worker, 0), syscall.ESRCH)
	}, 5*time.Second, 10*time.Millisecond, "the worker must not outlive the cancellation")
}

// TestCancellationKillsAWorkerThatHoldsNoOutput cancels a command whose worker
// ignores the request and has given up its output. Nothing delays completion
// then, and the worker must still not survive.
func TestCancellationKillsAWorkerThatHoldsNoOutput(t *testing.T) {
	script := `(trap '' TERM; sh -c 'printf "%s ready" $PPID'; exec >/dev/null; while :; do sleep 0.1; done) & wait`
	process, output, cancel := startCancellable(t, script, time.Minute)
	cancel()

	_, err := process.Wait()
	require.ErrorIs(t, err, context.Canceled)

	worker, err := strconv.Atoi(strings.Fields(output.text())[0])
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(worker, 0), syscall.ESRCH)
	}, 5*time.Second, 10*time.Millisecond, "the worker must not outlive the cancellation")
}

// TestBlockedInputAfterSuccessfulExitIsReported keeps a Read blocked past the
// wait delay after the command exited. Wait cannot abandon that Read, so it
// returns once the Read does.
func TestBlockedInputAfterSuccessfulExitIsReported(t *testing.T) {
	local.SetWaitDelay(t, 200*time.Millisecond)
	input, unblock := newGatedInput()
	t.Cleanup(unblock)
	leader := newMarkerWriter(" ")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	command := runtime.Command{Name: "sh", Args: []string{"-c", `printf '%s ' "$$" >&2; exit 0`}}
	process, err := local.New().Start(ctx, command, runtime.Options{Stdin: input, Stderr: leader})
	require.NoError(t, err)

	awaitReaped(t, leader)
	time.Sleep(500 * time.Millisecond)
	unblock()

	result, err := process.Wait()
	require.ErrorIs(t, err, exec.ErrWaitDelay)
	assert.Equal(t, 0, result.ExitCode)
}

func TestCancellationLeavesBlockingInputUnderCallerOwnership(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	input, unblock := newGatedInput()
	writer := newMarkerWriter("ready")
	command := runtime.Command{Name: "sh", Args: []string{"-c", "printf ready; sleep 30"}}

	process, err := local.New().Start(ctx, command, runtime.Options{Stdin: input, Stdout: writer})
	require.NoError(t, err)
	t.Cleanup(func() { unblock(); cancel(); _, _ = process.Wait() })

	awaitMarker(t, writer)
	select {
	case <-input.entered:
	case <-ctx.Done():
		t.Fatal("input copy did not start")
	}

	cancel()
	waited := waitAsync(process.Wait)

	select {
	case <-waited:
		t.Fatal("Wait returned before the caller released its input")
	case <-time.After(100 * time.Millisecond):
	}

	unblock()

	got := <-waited
	assert.ErrorIs(t, got.err, context.Canceled)
	assert.Equal(t, -1, got.result.ExitCode)

	select {
	case <-input.closed:
		t.Fatal("runtime closed caller-owned input")
	default:
	}
}

func TestStopCompletesGracefullyAndCanceledSignalsAreNotSent(t *testing.T) {
	writer := newMarkerWriter("ready")
	process := startShell(t, "trap 'printf stopped; exit 0' TERM; printf ready; while :; do sleep 0.1; done", writer)

	awaitMarker(t, writer)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	assert.ErrorIs(t, process.Stop(canceled), context.Canceled)
	assert.ErrorIs(t, process.Kill(canceled), context.Canceled)
	require.NoError(t, process.Stop(t.Context()))

	result, err := process.Wait()
	require.NoError(t, err)
	assert.Equal(t, 0, result.ExitCode)
	assert.Contains(t, writer.text(), "stopped")
}

func TestSignalsAfterCompletionReturnNil(t *testing.T) {
	process, err := local.New().Start(t.Context(), runtime.Command{Name: "sh", Args: []string{"-c", "exit 0"}}, runtime.Options{})
	require.NoError(t, err)

	_, err = process.Wait()
	require.NoError(t, err)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	assert.NoError(t, process.Stop(t.Context()))
	assert.NoError(t, process.Kill(t.Context()))
	assert.NoError(t, process.Stop(canceled), "a completed process needs no signal, whatever the context")
	assert.NoError(t, process.Kill(canceled), "a completed process needs no signal, whatever the context")
}

func TestStopReachesStoppedGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	leader := newMarkerWriter("ready")
	command := runtime.Command{Name: "sh", Args: []string{"-c", `trap 'exit 3' TERM; printf '%s ready' "$$"; while :; do sleep 0.1; done`}}
	process, err := local.New().Start(ctx, command, runtime.Options{Stdout: leader})
	require.NoError(t, err)

	awaitMarker(t, leader)
	pid, err := strconv.Atoi(strings.Fields(leader.text())[0])
	require.NoError(t, err)

	// Job control stops a tool the same way.
	require.NoError(t, syscall.Kill(-pid, syscall.SIGSTOP))
	require.NoError(t, process.Stop(t.Context()))

	result, err := process.Wait()
	require.NoError(t, err)
	assert.Equal(t, 3, result.ExitCode)
}

func TestStopDoesNotEscalateAndKillIsExplicit(t *testing.T) {
	writer := newMarkerWriter("stopping")
	// The handler confirms SIGTERM delivery while keeping the process alive.
	process := startShell(t, "trap 'printf stopping' TERM; printf ready; while :; do sleep 0.1; done", writer)

	require.Eventually(t, func() bool { return strings.Contains(writer.text(), "ready") }, 5*time.Second, time.Millisecond)
	require.NoError(t, process.Stop(t.Context()))
	awaitMarker(t, writer)

	waited := waitAsync(process.Wait)

	select {
	case <-waited:
		t.Fatal("Stop terminated a process that handles SIGTERM")
	case <-time.After(200 * time.Millisecond):
	}

	require.NoError(t, process.Kill(t.Context()))

	got := <-waited
	assert.Equal(t, -1, got.result.ExitCode)
	assert.Equal(t, "SIGKILL", got.result.Signal)
	assert.Equal(t, 1, strings.Count(writer.text(), "stopping"))
}

func TestOutputHeldByWorkerIsDiscardedAndKeepsExitCode(t *testing.T) {
	local.SetWaitDelay(t, 200*time.Millisecond)

	for _, code := range []int{0, 7} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			process, _, _ := startConnectedWorker(t, fmt.Sprintf(`"$@" & exit %d`, code), heldOutput)

			result, err := process.Wait()

			assert.Equal(t, code, result.ExitCode)
			assert.ErrorIs(t, err, runtime.ErrOutputDiscarded)
			assert.NotErrorIs(t, err, exec.ErrWaitDelay)
		})
	}
}

func TestRuntimeReapsWithoutCallingWait(t *testing.T) {
	writer := newMarkerWriter("ready")
	process := startShell(t, "printf '%s ready' \"$$\"", writer)

	awaitReaped(t, writer)

	result, err := process.Wait()
	require.NoError(t, err)
	assert.Equal(t, 0, result.ExitCode)
}

func TestSharedWriterKeepsWriteOrder(t *testing.T) {
	command := runtime.Command{Name: "sh", Args: []string{"-c", "echo a; echo b >&2; echo c"}}

	for range 20 {
		var output bytes.Buffer
		process, err := local.New().Start(t.Context(), command, runtime.Options{Stdout: &output, Stderr: &output})
		require.NoError(t, err)

		_, err = process.Wait()
		require.NoError(t, err)
		require.Equal(t, "a\nb\nc\n", output.String())
	}
}

// TestTerminationReachesWorkersAfterLeaderExit covers launchers that exit while
// workers still hold their output. A blocked caller writer keeps the command
// from completing, so the test does not depend on acting within the five
// seconds of output forwarding after exit.
func TestTerminationReachesWorkersAfterLeaderExit(t *testing.T) {
	for _, tt := range []struct {
		name      string
		terminate func(context.CancelFunc, runtime.Process) error
		wantErr   error
	}{
		{
			name:      "cancel",
			terminate: func(cancel context.CancelFunc, _ runtime.Process) error { cancel(); return nil },
			wantErr:   context.Canceled,
		},
		{
			name:      "stop",
			terminate: func(_ context.CancelFunc, process runtime.Process) error { return process.Stop(t.Context()) },
		},
		{
			name:      "kill",
			terminate: func(_ context.CancelFunc, process runtime.Process) error { return process.Kill(t.Context()) },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input, release, err := os.Pipe()
			require.NoError(t, err)
			t.Cleanup(func() { _ = input.Close(); _ = release.Close() })
			leader := newMarkerWriter(" ")
			output, unblock := newBlockedOutput()

			script := `printf '%s ' "$$" >&2; "$@" </dev/null & read -r _; printf done; exit 0`
			options := runtime.Options{Stdin: input, Stdout: output, Stderr: leader}
			process, worker, cancel := startConnectedWorker(t, script, options)
			// Registered after the process cleanup, so the writer is released
			// before that cleanup waits for the process.
			t.Cleanup(unblock)
			require.NoError(t, release.Close())
			awaitReaped(t, leader)

			select {
			case <-output.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("output forwarding did not start")
			}

			waited := waitAsync(process.Wait)

			select {
			case <-waited:
				t.Fatal("Wait returned before output forwarding finished")
			case <-time.After(100 * time.Millisecond):
			}

			require.NoError(t, tt.terminate(cancel, process))
			_, err = worker.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF, "the worker must terminate with the exited leader's group")

			unblock()
			got := <-waited
			assert.Equal(t, 0, got.result.ExitCode)
			// For stop and kill the error depends on whether the wait delay has
			// passed since the leader exited, so it is left unchecked.
			if tt.wantErr != nil {
				assert.ErrorIs(t, got.err, tt.wantErr)
			}
		})
	}
}

// TestCancellationStopsForkingGroup cancels a command while it starts workers.
// A worker that escapes the request to terminate is killed after the grace
// period. One that also escapes the kill keeps the output open for longer
// than the wait delay, so forwarding fails.
func TestCancellationStopsForkingGroup(t *testing.T) {
	local.SetWaitDelay(t, time.Second)

	script := `printf ready; i=0; while [ $i -lt 100 ]; do sleep 5 & i=$((i+1)); done; wait`

	for round := range 30 {
		ready := newMarkerWriter("ready")
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		command := runtime.Command{Name: "sh", Args: []string{"-c", script}}

		options := runtime.Options{Stdout: ready, GracePeriod: 100 * time.Millisecond}
		process, err := local.New().Start(ctx, command, options)
		require.NoError(t, err)

		awaitMarker(t, ready)
		time.Sleep(time.Duration(round%10) * time.Millisecond)
		cancel()

		_, err = process.Wait()
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, runtime.ErrOutputDiscarded,
			"round %d: a worker escaped the termination", round)
	}
}
