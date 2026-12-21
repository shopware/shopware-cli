// Package orchestration wires command execution for the CLI's workflows. It is
// the single place that knows the runtime implementations.
//
// A command gets its executor from NewExecutor, which runs commands on the
// host. A command that runs in containers describes them with
// runtime.ContainerOptions, usually from DefaultContainerOptions, and creates
// its executor on the runtime from NewContainerRuntime. A command that can
// run again as a whole in the CLI image calls RunInContainer.
package orchestration

import (
	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/podman"
)

// NewExecutor returns the executor for the CLI's workflows on the local
// runtime.
func NewExecutor() *executor.Executor {
	return executor.New(local.New())
}

// NewContainerRuntime returns a runtime that runs each command in a
// disposable container described by options. The engine is RuntimeDocker or
// RuntimePodman, as SelectRuntime returns it.
func NewContainerRuntime(engine string, options runtime.ContainerOptions) runtime.Runtime {
	engineOptions := docker.Options{
		Image:      options.Image,
		Entrypoint: options.Entrypoint,
		Mounts:     options.Mounts,
		Env:        options.Env,
		User:       options.User,
	}

	if engine == RuntimePodman {
		return podman.New(local.New(), engineOptions)
	}

	return docker.New(local.New(), engineOptions)
}
