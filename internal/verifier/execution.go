package verifier

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	executionruntime "github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/validation"
	"github.com/shopware/shopware-cli/logging"
)

type ToolError = validation.ToolError

// Subprocess operations identify tool attempts in telemetry.
const (
	OperationCheck          = "check"
	OperationFix            = "fix"
	OperationFormat         = "format"
	OperationAnalyse        = "analyse"
	OperationComposerUpdate = "composer_update"
)

type SubprocessResult struct {
	Operation string
	Command   []string
	Dir       string
	Stdout    string
	Stderr    string
	Err       error
	// Duration measures the command attempt, including time spent starting it.
	Duration time.Duration
	// Started is false when the process could not start.
	Started bool
	// ExitCode is -1 when the process did not start or did not exit by itself.
	ExitCode int
	// Usage is nil when the runtime reports no resource usage.
	Usage *executionruntime.ResourceUsage
}

func (r SubprocessResult) ToolError(err error) *ToolError {
	return &ToolError{
		Err:     err,
		Command: r.Command,
		Dir:     r.Dir,
		Stdout:  r.Stdout,
		Stderr:  r.Stderr,
	}
}

// cpuTimeCoversChildren is false on Windows, where a process's CPU time leaves out the processes it starts,
// so cpu_ms is not sent there. It is a variable so tests can cover both cases.
var cpuTimeCoversChildren = runtime.GOOS != "windows"

// cpuTime is the user and system CPU time of the process and the children it waited for.
func (r SubprocessResult) cpuTime() time.Duration {
	if r.Usage == nil {
		return 0
	}
	return r.Usage.CPUTime
}

// stoppedError reports why a command was stopped, such as the QA timeout, in
// place of the bare context error. The runtime's error stays in the chain.
type stoppedError struct{ cause, err error }

func (e stoppedError) Error() string   { return e.cause.Error() }
func (e stoppedError) Unwrap() []error { return []error{e.cause, e.err} }

// ToolExecution delivers findings synchronously and collects applied changes and failures.
// Finding callbacks run under the mutex and must not call back into the helper.
type ToolExecution struct {
	runner       *executor.Executor
	mu           sync.Mutex
	finalized    bool
	result       ToolResult
	onFindings   func([]validation.CheckResult) bool
	onSubprocess func(SubprocessResult)
}

// NewToolExecution returns a helper whose tools run their commands through runner.
func NewToolExecution(runner *executor.Executor, onFindings func([]validation.CheckResult) bool) *ToolExecution {
	return &ToolExecution{
		runner:     runner,
		onFindings: onFindings,
	}
}

// runDirectories waits for every directory, without cancelling sibling work
// when one invocation reports an error through ToolExecution.
func runDirectories(ctx context.Context, directories []string, run func(string)) {
	var group sync.WaitGroup
	for _, directory := range directories {
		if ctx.Err() != nil {
			break
		}
		group.Go(func() {
			if ctx.Err() == nil {
				run(directory)
			}
		})
	}
	group.Wait()
}

// Runner builds the commands that tools pass to Run.
func (e *ToolExecution) Runner() *executor.Executor {
	return e.runner
}

// Run executes cmd and records its output and telemetry. Prefer one of the
// Operation constants for operation to keep telemetry values consistent.
func (e *ToolExecution) Run(ctx context.Context, operation string, cmd *executor.Command) SubprocessResult {
	description := cmd.Description()
	result := SubprocessResult{
		Operation: operation,
		Command:   append([]string{description.Name}, description.Args...),
		Dir:       description.Dir,
		ExitCode:  -1,
	}
	// The environment is left out because it can hold credentials.
	logging.FromContext(ctx).Debugf("Executing command: %s", strings.Join(result.Command, " "))

	started := time.Now()
	process, err := cmd.Start(ctx, executor.Options{
		Capture: executor.CaptureSeparate,
	})
	if err == nil {
		var outcome executor.Result
		outcome, err = process.Wait()

		result.Started = true
		result.ExitCode = outcome.ExitCode
		result.Usage = outcome.Usage
		result.Stdout = string(outcome.Output.Stdout)
		result.Stderr = string(outcome.Output.Stderr)
	}
	if cause := context.Cause(ctx); err != nil && cause != nil {
		err = stoppedError{
			cause: cause,
			err:   err,
		}
	}
	result.Err = err
	result.Duration = time.Since(started)

	if e.onSubprocess != nil {
		e.onSubprocess(result)
	}
	return result
}

func (e *ToolExecution) AddFindings(findings ...validation.CheckResult) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.assertOpen()
	if len(findings) == 0 {
		return
	}
	if e.onFindings(findings) {
		e.result.HasFindings = true
	}
}

// AddChangedFiles records confirmed applied changes, including partial successes.
// Paths must be absolute or relative to ToolConfig.RootDir. RunTools normalizes
// and deduplicates them after the tool and its cleanup finish.
func (e *ToolExecution) AddChangedFiles(paths ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.assertOpen()
	e.result.ChangedFiles = append(e.result.ChangedFiles, paths...)
}

// parsedToolReport retains valid entries alongside malformed report errors.
// Changed paths describe native output fields, not remaining findings.
type parsedToolReport struct {
	findings     []validation.CheckResult
	changedFiles []string
	errors       []error
}

func (e *ToolExecution) Fail(err *ToolError) {
	if err == nil || err.Err == nil {
		panic("ToolExecution.Fail requires a non-nil error")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.assertOpen()
	e.result.Errors = append(e.result.Errors, *err)
}

// finalize transfers the result after tool cleanup and prioritizes cancellation.
// Further reporting is a programmer error.
func (e *ToolExecution) finalize(cancellation error) ToolResult {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.assertOpen()
	if cancellation != nil {
		index := slices.IndexFunc(e.result.Errors, func(failure ToolError) bool {
			return errors.Is(failure, cancellation)
		})
		if index < 0 {
			e.result.Errors = append([]ToolError{{
				Err: cancellation,
			}}, e.result.Errors...)
		} else if index > 0 {
			failure := e.result.Errors[index]
			copy(e.result.Errors[1:index+1], e.result.Errors[:index])
			e.result.Errors[0] = failure
		}
	}
	e.finalized = true
	return e.result
}

// assertOpen requires mu to be held.
func (e *ToolExecution) assertOpen() {
	if e.finalized {
		panic("ToolExecution is finalized")
	}
}
