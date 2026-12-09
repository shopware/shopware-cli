package verifier

import (
	"testing"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
)

func newTestExecutor() *executor.Executor {
	return executor.New(local.New())
}

// testExitError returns the error the executor reports for an unsuccessful exit.
func testExitError(t *testing.T, code int) error {
	t.Helper()
	return &runtime.ExitError{Code: code}
}
