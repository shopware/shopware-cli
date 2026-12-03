//go:build unix

package verifier

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// workerCommand starts a worker that inherits the output, then creates the
// ready file. A worker that outlives the command keeps the output open, which
// the result reports as discarded output.
const workerCommand = `sleep 30 & : > "$1"; wait`

func TestToolCancellationStopsWorkerProcesses(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	execution := NewToolExecution(newTestExecutor(), nil)
	done := make(chan SubprocessResult, 1)
	go func() {
		cmd := execution.Runner().Command("sh", "-c", workerCommand, "sh", ready)
		done <- execution.Run(ctx, OperationCheck, cmd)
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(ready)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	cancel()

	result := <-done
	assert.ErrorIs(t, result.Err, context.Canceled)
	assert.NotErrorIs(t, result.Err, runtime.ErrOutputDiscarded)
}

func TestQATimeoutStopsWorkerProcesses(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	ctx, cancel, err := WithQATimeout(t.Context(), "1s", true)
	require.NoError(t, err)
	defer cancel()

	execution := NewToolExecution(newTestExecutor(), nil)
	cmd := execution.Runner().Command("sh", "-c", workerCommand, "sh", ready)
	result := execution.Run(ctx, OperationCheck, cmd)

	require.FileExists(t, ready)
	assert.ErrorIs(t, result.Err, context.DeadlineExceeded)
	assert.NotErrorIs(t, result.Err, runtime.ErrOutputDiscarded)
	assert.ErrorIs(t, result.Err, ErrQATimeout, "the result names the timeout as the reason")
	assert.ErrorIs(t, QAPhaseError(ctx, QAPhaseExecution, result.Err), ErrQATimeout)
}
