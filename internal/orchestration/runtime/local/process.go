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

	// done publishes result and err, which only reap writes.
	done   chan struct{}
	result runtime.Result
	err    error

	// mu orders termination signals with completion.
	mu           sync.Mutex
	finished     bool
	cancellation error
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

// watchCancellation kills the process group when ctx is canceled before
// completion. The returned function stops watching and waits for a running kill.
func (p *process) watchCancellation(ctx context.Context) func() {
	killed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(killed)

		p.mu.Lock()
		defer p.mu.Unlock()
		p.cancellation = errors.Join(ctx.Err(), killGroup(p.cmd.Process))
	})

	return func() {
		if !stop() {
			<-killed
		}
	}
}

// reap waits for exit and output before it stops cancellation, so cancellation
// still reaches workers that hold the output after the command itself exited.
// A context that ends while output is still being forwarded is therefore
// reported as cancellation, even when the command already exited successfully.
func (p *process) reap(stopCancellation func()) {
	waitErr := p.cmd.Wait()
	outputErr := p.output.wait()
	stopCancellation()

	p.mu.Lock()
	p.finished = true
	cancellation := p.cancellation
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
	result := runtime.Result{
		ExitCode: -1,
	}
	if state := p.cmd.ProcessState; state != nil {
		result.ExitCode = state.ExitCode()
		result.Signal = terminationSignal(state)
		result.Usage = &runtime.ResourceUsage{
			CPUTime: state.UserTime() + state.SystemTime(),
		}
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
