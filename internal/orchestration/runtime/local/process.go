package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// process reaps one command and publishes its outcome to every Wait caller.
type process struct {
	cmd     *exec.Cmd
	output  outputs
	logger  *zap.SugaredLogger
	started time.Time

	// grace is the time a cancelled command gets before it is killed.
	grace time.Duration

	// done publishes result and err, which only reap writes.
	done   chan struct{}
	result runtime.Result
	err    error

	// mu orders the signals of Stop and Kill with completion.
	mu       sync.Mutex
	finished bool
}

// Wait blocks until the command has exited and its output is forwarded. Every
// call returns the same outcome with its own copy of the resource usage.
func (p *process) Wait() (runtime.Result, error) {
	<-p.done

	result := p.result
	if result.Usage != nil {
		usage := *result.Usage
		result.Usage = &usage
	}

	return result, p.err
}

// Stop requests graceful termination of the process group.
func (p *process) Stop(ctx context.Context) error {
	return p.signal(ctx, terminateGroup)
}

// Kill forcefully terminates the process group.
func (p *process) Kill(ctx context.Context) error {
	return p.signal(ctx, killGroup)
}

// signal does nothing once the process has completed, whatever the context,
// because its group ID may then belong to unrelated processes.
func (p *process) signal(ctx context.Context, send func(*os.Process) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.finished {
		return nil
	}

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("cannot signal local process: %w", err)
	}

	if err := send(p.cmd.Process); err != nil {
		return fmt.Errorf("cannot signal local process: %w", err)
	}

	return nil
}

// terminateOnCancel ends the process group of a command whose context was
// cancelled. The group is asked to terminate and is killed when the command
// has not completed after the grace period. Without a grace period it is
// killed at once.
func (p *process) terminateOnCancel(ctx context.Context) {
	detached := context.WithoutCancel(ctx)

	if p.grace > 0 {
		_ = p.Stop(detached)

		select {
		case <-p.done:
			return
		case <-time.After(p.grace):
		}
	}

	_ = p.Kill(detached)
}

// reap waits until the command has exited and its output is forwarded. A
// context that ended by then is reported as cancellation, even when the
// command exited successfully. stopWatching drops the watch on the context.
func (p *process) reap(ctx context.Context, stopWatching func() bool) {
	waitErr := p.cmd.Wait()
	outputErr := p.output.wait()

	cancellation := ctx.Err()

	// The command has ended, so a worker that is still alive after a
	// cancellation is a leftover.
	if cancellation != nil {
		cancellation = errors.Join(cancellation, killGroup(p.cmd.Process))
	}

	stopWatching()

	p.mu.Lock()
	p.finished = true
	p.mu.Unlock()

	p.result, p.err = p.outcome(waitErr, outputErr, cancellation)

	// Error texts can contain tool output, arguments or environment values, so
	// only the outcome is logged.
	p.logger.Debugw("Completed local command", "event", "process_completed",
		"exit_code", p.result.ExitCode, "duration", time.Since(p.started), "failed", p.err != nil)

	close(p.done)
}

// outcome reports the exit code in the result and only the runtime's own
// failures as the error. The consumer decides what an unsuccessful exit means.
func (p *process) outcome(waitErr, outputErr, cancellation error) (runtime.Result, error) {
	result := runtime.Result{ExitCode: -1}
	if state := p.cmd.ProcessState; state != nil {
		result.ExitCode = state.ExitCode()
		result.Signal = terminationSignal(state)
		result.Usage = &runtime.ResourceUsage{CPUTime: state.UserTime() + state.SystemTime()}
	}

	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		waitErr = nil
	}

	if waitErr != nil {
		waitErr = fmt.Errorf("cannot wait for %q: %w", p.cmd.Args[0], waitErr)
	}

	return result, errors.Join(cancellation, waitErr, outputErr)
}
