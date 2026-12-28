package docker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// startPollInterval is how often a signal checks whether a created container
// runs by now.
const startPollInterval = 50 * time.Millisecond

// signalAttempts bounds how often a refused signal is sent again. With the
// poll interval that is five seconds of waiting for a container to run, plus
// the time the engine calls take. It is a variable so tests can replace it.
var signalAttempts = 100

// disposableProcess follows one container and publishes its outcome to every Wait caller.
type disposableProcess struct {
	rt      *Runtime
	id      string
	client  runtime.Process // The attached engine client.
	logger  *zap.SugaredLogger
	started time.Time

	// exited is closed when the attached client returned. The container can no
	// longer be signalled then.
	exited chan struct{}

	// done publishes result and err, which only reap writes.
	done   chan struct{}
	result runtime.Result
	err    error
}

// Wait returns the shared outcome after the container was removed.
func (p *disposableProcess) Wait() (runtime.Result, error) {
	<-p.done

	return p.result, p.err
}

// Stop asks the command to end with SIGTERM.
func (p *disposableProcess) Stop(ctx context.Context) error {
	return p.signal(ctx, "SIGTERM")
}

// Kill ends the command with SIGKILL.
func (p *disposableProcess) Kill(ctx context.Context) error {
	return p.signal(ctx, "SIGKILL")
}

// ended reports whether the attached client returned.
func (p *disposableProcess) ended() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

// signal sends the signal to the container. It returns nil once the command
// has ended and sends nothing when ctx is done.
//
// The engine refuses a signal for a container that does not run, which happens
// in two situations. Start returns before the engine runs the container, so an
// early signal is sent again until the container runs. And the command can end
// while the signal is on its way, which is no failure. The signal is sent at
// most signalAttempts times, then the engine's refusal is returned.
func (p *disposableProcess) signal(ctx context.Context, name string) error {
	var refusal error

	// The container can start between a refused signal and reading its state.
	// The signal is then sent again once without waiting.
	startedMeanwhile := false

	for range signalAttempts {
		if p.ended() {
			return nil
		}

		if err := ctx.Err(); err != nil {
			return fmt.Errorf("cannot signal container: %w", err)
		}

		_, err := p.rt.run(ctx, runtime.Options{}, "kill", "--signal", name, p.id)
		if err == nil {
			return nil
		}

		var refused engineError
		if !errors.As(err, &refused) {
			return fmt.Errorf("cannot signal container: %w", err)
		}

		refusal = err
		status, stateErr := p.rt.run(ctx, runtime.Options{}, "inspect", "--format", "{{.State.Status}}", p.id)

		switch {
		case p.ended(), stateErr == nil && status == "exited":
			return nil
		case ctx.Err() != nil:
			return fmt.Errorf("cannot signal container: %w", ctx.Err())
		case stateErr == nil && status == "running" && !startedMeanwhile:
			startedMeanwhile = true
		case stateErr == nil && status == "created":
			select {
			case <-p.exited:
				return nil
			case <-ctx.Done():
				return fmt.Errorf("cannot signal container: %w", ctx.Err())
			case <-time.After(startPollInterval):
			}
		default:
			return fmt.Errorf("cannot signal container: %w", refusal)
		}
	}

	return fmt.Errorf("cannot signal container: %w", refusal)
}

// reap waits for the attached client, reads the recorded exit code and removes
// the container. A cancelled context ends the client, and the removal then ends
// the container. Inspection and removal each get their own time limit.
func (p *disposableProcess) reap(ctx context.Context) {
	_, clientErr := p.client.Wait()
	close(p.exited)

	result := runtime.Result{
		ExitCode: -1,
	}

	// A client that cancellation ended leaves no exit code to read. A client
	// that returned by itself does, also when the context ended just after.
	var stateErr error
	if clientErr == nil || ctx.Err() == nil {
		result.ExitCode, stateErr = p.rt.exitCode(ctx, p.id)
	}

	p.result = result
	p.err = errors.Join(clientErr, stateErr, p.rt.removeDetached(ctx, p.id))

	// Error texts can contain tool output, so only the outcome is logged.
	p.logger.Debugw("Completed container command", "event", "container_completed",
		"exit_code", p.result.ExitCode, "duration", time.Since(p.started), "failed", p.err != nil)

	close(p.done)
}
