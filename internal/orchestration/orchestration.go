// Package orchestration wires command execution for the CLI's workflows. It is
// the single place that knows the runtime implementations.
//
// A command gets its executor from NewExecutor, which runs commands on the
// host. A command that runs in containers describes them with
// runtime.ContainerOptions, usually from DefaultContainerOptions, and creates
// its executor on the runtime from NewContainerRuntime.
package orchestration

import (
	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
)

// NewExecutor returns the executor for the CLI's workflows on the local
// runtime.
func NewExecutor() *executor.Executor {
	return executor.New(local.New())
}

// NewContainerRuntime returns a runtime that runs each command in a
// disposable container described by options. It selects the container engine,
// which is Docker so far.
func NewContainerRuntime(options runtime.ContainerOptions) runtime.Runtime {
	return docker.New(local.New(), docker.Options{
		Image:      options.Image,
		Entrypoint: options.Entrypoint,
		Mounts:     options.Mounts,
		Env:        options.Env,
		User:       options.User,
	})
}
