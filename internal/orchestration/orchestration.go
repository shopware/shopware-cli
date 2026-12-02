// Package orchestration wires command execution for the CLI's workflows.
package orchestration

import (
	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
)

// NewExecutor returns the executor for the CLI's workflows. It is the single
// place that selects the runtime. Today that is the local runtime.
func NewExecutor() *executor.Executor {
	return executor.New(local.New())
}
