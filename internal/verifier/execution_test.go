package verifier

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/validation"
)

func TestToolExecutionPrioritizesCancellation(t *testing.T) {
	for _, cause := range []error{ErrQATimeout, context.Canceled, errors.New("signal received")} {
		for _, alreadyReported := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reported=%t", cause, alreadyReported), func(t *testing.T) {
				execution := NewToolExecution(newTestExecutor(), nil)
				failure := errors.New("subprocess killed")
				detail := ToolError{
					Err:     failure,
					Command: []string{"tool"},
					Dir:     "dir",
					Stdout:  "out",
					Stderr:  "err",
				}
				execution.Fail(&detail)
				if alreadyReported {
					execution.Fail(&ToolError{
						Err:     fmt.Errorf("interrupted: %w", cause),
						Command: []string{"other"},
					})
				}
				result := execution.finalize(cause)
				require.Len(t, result.Errors, 2)
				assert.ErrorIs(t, result.Errors[0], cause)
				assert.Equal(t, detail, result.Errors[1])
				if alreadyReported {
					assert.Equal(t, []string{"other"}, result.Errors[0].Command)
				}
			})
		}
	}
}

func TestToolExecutionCollectsConcurrentFailures(t *testing.T) {
	execution := NewToolExecution(newTestExecutor(), func([]validation.CheckResult) bool { return true })
	failure := errors.New("cannot run tool")
	var group sync.WaitGroup
	for range 3 {
		group.Go(func() {
			execution.Fail(&ToolError{
				Err: failure,
			})
		})
	}
	group.Wait()
	require.Len(t, execution.finalize(nil).Errors, 3)
}

func TestToolExecutionRunDeliversDiagnosticsWithoutReportingFailure(t *testing.T) {
	execution := NewToolExecution(newTestExecutor(), func([]validation.CheckResult) bool { return false })
	delivered := false
	execution.onSubprocess = func(subprocess SubprocessResult) {
		delivered = true
		assert.Equal(t, "output", subprocess.Stdout)
	}
	subprocess := execution.Run(t.Context(), OperationCheck, execution.Runner().Command("sh", "-c", "printf output; exit 1"))
	assert.True(t, delivered)
	require.Error(t, subprocess.Err)
	cause := errors.New("cannot parse output")
	execution.Fail(subprocess.ToolError(cause))
	execution.onSubprocess = nil
	subprocess = execution.Run(t.Context(), OperationCheck, execution.Runner().Command("/missing-executable"))
	require.Error(t, subprocess.Err)
	result := execution.finalize(nil)
	require.Len(t, result.Errors, 1, "Run must leave failure classification to the tool")
	assert.ErrorIs(t, result.Errors[0], cause)
}

func TestToolExecutionRunReportsCommandForDiagnostics(t *testing.T) {
	dir := t.TempDir()
	execution := NewToolExecution(newTestExecutor(), nil)
	cmd := execution.Runner().Command("sh", "-c", "printf out; printf err >&2; exit 3").
		WithDir(dir)

	subprocess := execution.Run(t.Context(), OperationCheck, cmd)

	failure := subprocess.ToolError(subprocess.Err)
	assert.Equal(t, []string{"sh", "-c", "printf out; printf err >&2; exit 3"}, failure.Command)
	assert.Equal(t, dir, failure.Dir)
	assert.Equal(t, "out", failure.Stdout)
	assert.Equal(t, "err", failure.Stderr)
	assert.True(t, expectedExit(subprocess.Err, 3))
}

func TestToolExecutionRunTelemetry(t *testing.T) {
	for _, tt := range []struct {
		name   string
		script string
		code   int
	}{
		{"success", "exit 0", 0},
		{"nonzero exit", "exit 2", 2},
		{"signal", "printf partial; kill -TERM $$", -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			execution := NewToolExecution(newTestExecutor(), func([]validation.CheckResult) bool { return false })
			var tags map[string]string
			execution.onSubprocess = func(result SubprocessResult) {
				tags = subprocessTelemetryTags("test", result)
			}
			result := execution.Run(t.Context(), OperationCheck, execution.Runner().Command("sh", "-c", tt.script))
			assert.Equal(t, "check", result.Operation)
			require.True(t, result.Started)
			assert.Equal(t, tt.code, result.ExitCode)
			assert.Positive(t, result.Duration)
			assert.Equal(t, "test", tags[tracking.TagTool])
			assert.Equal(t, "check", tags[tracking.TagOperation])
			assert.Equal(t, "true", tags[tracking.TagStarted])
			duration, err := strconv.ParseInt(tags[tracking.TagDurationMS], 10, 64)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, duration, int64(0))
			cpu, err := strconv.ParseInt(tags[tracking.TagCPUMS], 10, 64)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, cpu, int64(0))
			assert.Equal(t, "0", tags[tracking.TagStderrBytes])
			if tt.code == -1 {
				assert.Equal(t, "partial", result.Stdout)
				assert.Equal(t, "7", tags[tracking.TagStdoutBytes])
				assert.NotContains(t, tags, tracking.TagExitCode)
			} else {
				assert.Equal(t, "0", tags[tracking.TagStdoutBytes])
				assert.Equal(t, strconv.Itoa(tt.code), tags[tracking.TagExitCode])
			}
		})
	}
	execution := NewToolExecution(newTestExecutor(), func([]validation.CheckResult) bool { return false })
	var tags map[string]string
	execution.onSubprocess = func(result SubprocessResult) {
		tags = subprocessTelemetryTags("test", result)
	}
	result := execution.Run(t.Context(), OperationCheck, execution.Runner().Command("/missing-executable"))
	require.Error(t, result.Err)
	assert.False(t, result.Started)
	assert.Positive(t, result.Duration)
	assert.Equal(t, "false", tags[tracking.TagStarted])
	assert.Equal(t, "check", tags[tracking.TagOperation])
	assert.NotContains(t, tags, tracking.TagExitCode)
	assert.NotContains(t, tags, tracking.TagCPUMS)
	assert.Contains(t, tags, tracking.TagDurationMS)
	assert.Equal(t, "0", tags[tracking.TagStdoutBytes])
	assert.Equal(t, "0", tags[tracking.TagStderrBytes])
}

func runCheckTool(t *testing.T, target runtime.Runtime, tool CheckTool, config ToolConfig) validation.ToolReport {
	t.Helper()
	t.Setenv("DO_NOT_TRACK", "1")
	result := RunTools(t.Context(), executor.New(target), ToolList[CheckTool]{tool}, nil, config, nil, func(tool CheckTool, execution *ToolExecution) ToolSummary {
		return tool.Check(t.Context(), config, execution)
	})[0]
	assert.Empty(t, result.ChangedFiles)
	return result
}

func runFixTool(t *testing.T, target runtime.Runtime, tool FixTool, config ToolConfig) validation.ToolReport {
	t.Helper()
	return runFixToolWithDryRun(t, target, tool, config, false)
}

func runFixToolWithDryRun(
	t *testing.T,
	target runtime.Runtime,
	tool FixTool,
	config ToolConfig,
	dryRun bool,
) validation.ToolReport {
	t.Helper()
	t.Setenv("DO_NOT_TRACK", "1")
	result := RunTools(t.Context(), executor.New(target), ToolList[FixTool]{tool}, nil, config, nil, func(tool FixTool, execution *ToolExecution) ToolSummary {
		return tool.Fix(t.Context(), config, execution, dryRun)
	})[0]
	if dryRun {
		assert.Empty(t, result.ChangedFiles)
	}
	return result
}

func runFormatTool(t *testing.T, target runtime.Runtime, tool FormatTool, config ToolConfig, dryRun bool) validation.ToolReport {
	t.Helper()
	t.Setenv("DO_NOT_TRACK", "1")
	result := RunTools(t.Context(), executor.New(target), ToolList[FormatTool]{tool}, nil, config, nil, func(tool FormatTool, execution *ToolExecution) ToolSummary {
		return tool.Format(t.Context(), config, execution, dryRun)
	})[0]
	if dryRun {
		assert.Empty(t, result.ChangedFiles)
	}
	return result
}

func TestToolExecutionRunTelemetryWithoutChildCPUTime(t *testing.T) {
	original := cpuTimeCoversChildren
	t.Cleanup(func() { cpuTimeCoversChildren = original })
	cpuTimeCoversChildren = false

	execution := NewToolExecution(newTestExecutor(), func([]validation.CheckResult) bool { return false })
	var tags map[string]string
	execution.onSubprocess = func(result SubprocessResult) {
		tags = subprocessTelemetryTags("test", result)
	}
	execution.Run(t.Context(), OperationCheck, execution.Runner().Command("sh", "-c", "exit 0"))

	assert.Equal(t, "true", tags[tracking.TagStarted])
	assert.NotContains(t, tags, tracking.TagCPUMS)
}

func TestToolExecutionRejectsUseAfterFinalization(t *testing.T) {
	for name, operation := range map[string]func(*ToolExecution){
		"findings":       func(e *ToolExecution) { e.AddFindings(validation.CheckResult{}) },
		"empty findings": func(e *ToolExecution) { e.AddFindings() },
		"changes":        func(e *ToolExecution) { e.AddChangedFiles("file.php") },
		"empty changes":  func(e *ToolExecution) { e.AddChangedFiles() },
		"failure": func(e *ToolExecution) {
			e.Fail(&ToolError{
				Err: errors.New("failure"),
			})
		},

		"finalization": func(e *ToolExecution) { e.finalize(nil) },
	} {
		t.Run(name, func(t *testing.T) {
			delivered := false
			execution := NewToolExecution(newTestExecutor(), func([]validation.CheckResult) bool {
				delivered = true
				return true
			})
			execution.finalize(nil)
			assert.Panics(t, func() { operation(execution) })
			assert.False(t, delivered)
		})
	}
}
