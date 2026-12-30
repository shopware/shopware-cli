package executor

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync/atomic"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/logging"
)

// nextExecutionID correlates concurrent attempts, including repeated commands.
var nextExecutionID atomic.Uint64

// Command describes a reusable invocation. Derived settings leave the original
// unchanged. Methods may be called concurrently.
type Command struct {
	target runtime.Runtime
	spec   runtime.Command
}

// Description returns an independent copy of the command specification.
// Its environment can contain credentials, so diagnostics must not log Env.
func (c *Command) Description() runtime.Command {
	description := c.spec
	description.Args = slices.Clone(description.Args)
	description.Env = maps.Clone(description.Env)
	return description
}

// WithDir returns a copy with the target working directory replaced.
func (c *Command) WithDir(dir string) *Command {
	derived := *c
	derived.spec.Dir = dir
	return &derived
}

// WithEnv returns a copy with env overlaid on the command's target environment.
func (c *Command) WithEnv(env map[string]string) *Command {
	derived := *c
	derived.spec.Env = overlayEnv(c.spec.Env, env)
	return &derived
}

// WithoutEnv returns a copy without a target environment. Followed by WithEnv
// it replaces the environment.
func (c *Command) WithoutEnv() *Command {
	derived := *c
	derived.spec.Env = nil
	return &derived
}

// Start starts the command. The context controls execution lifetime, including
// after Start returns. With capture, the runtime receives writers that retain
// the output and forward it to the caller's writers.
// A successful start returns a process whose Wait method observes completion.
// It does not establish that the workload will exit successfully.
// The runtime's own log events carry the execution ID for correlation.
func (c *Command) Start(ctx context.Context, options Options) (*Process, error) {
	if c.target == nil {
		return nil, errors.New("cannot start command: the executor has no runtime")
	}

	options, output, err := captureOptions(options)
	if err != nil {
		return nil, err
	}

	logger := logging.FromContext(ctx).With("execution_id", nextExecutionID.Add(1))
	ctx = logging.WithLogger(ctx, logger)

	started, err := c.target.Start(ctx, c.Description(), options.runtimeOptions())
	if err != nil {
		// The error can hold arguments or environment values, so it is not logged.
		logger.Debugw("Cannot start command", "event", "executor_start_failed", "executable", c.spec.Name)
		return nil, err
	}

	return &Process{
		process: started,
		capture: output,
	}, nil
}

// Process is a started command. It adds captured output to the runtime's
// result and turns an unsuccessful exit into a *runtime.ExitError. Its methods
// may be called concurrently.
type Process struct {
	process runtime.Process
	capture *capture // Nil without capture.
}

// Wait blocks until the process has exited and output forwarding and cleanup
// are done. It returns the runtime's failure, joined with ErrCaptureLimit when
// output was cut off, or an ExitError when the workload exited unsuccessfully
// without either. On error, the result still holds the exit code and the
// captured output. Repeated or concurrent calls observe the same outcome and
// each caller owns its output. The first call takes the captured output. If
// the runtime gave up on a blocked writer, later writes still reach that
// writer but no result.
func (p *Process) Wait() (Result, error) {
	outcome, err := p.process.Wait()
	result := Result{
		Result: outcome,
	}

	if p.capture != nil {
		var limitErr error
		if result.Output, limitErr = p.capture.snapshot(); limitErr != nil {
			err = errors.Join(err, limitErr)
		}
	}

	if err == nil && result.ExitCode != 0 {
		err = &runtime.ExitError{
			Code:   result.ExitCode,
			Signal: result.Signal,
		}
	}

	return result, err
}

// Stop requests graceful termination without waiting for exit, as
// runtime.Process.Stop does.
func (p *Process) Stop(ctx context.Context) error {
	return p.process.Stop(ctx)
}

// Kill requests forceful termination without waiting for exit, as
// runtime.Process.Kill does.
func (p *Process) Kill(ctx context.Context) error {
	return p.process.Kill(ctx)
}

// Run starts the command and waits for exit, output forwarding and cleanup.
// An error is either a *runtime.ExitError for an unsuccessful exit or a failure
// of the runtime or the executor, such as ErrCaptureLimit, never both. Results
// and captured output remain available on failure. A startup failure has exit
// code -1.
func (c *Command) Run(ctx context.Context, options Options) (Result, error) {
	process, err := c.Start(ctx, options)
	if err != nil {
		return Result{
			Result: runtime.Result{
				ExitCode: -1,
			},
			Output: CapturedOutput{
				Mode: options.Capture,
			},
		}, err
	}

	return process.Wait()
}
