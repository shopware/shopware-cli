package orchestration

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/logging"
)

const (
	// RuntimeLocal runs commands on the host.
	RuntimeLocal = "local"
	// RuntimeDocker runs commands in containers of Docker.
	RuntimeDocker = "docker"
	// RuntimePodman runs commands in containers of Podman.
	RuntimePodman = "podman"
)

// RuntimeFlag is the name of the flag that selects the runtime of a command.
const RuntimeFlag = "runtime"

// Runtimes lists the values a user can select explicitly.
var Runtimes = []string{RuntimeLocal, RuntimeDocker, RuntimePodman}

// ValidateRuntime rejects an explicit selection that is not one of Runtimes.
// An empty selection is valid and leaves the choice to the configuration.
func ValidateRuntime(explicit string) error {
	if explicit != "" && !slices.Contains(Runtimes, explicit) {
		return fmt.Errorf("cannot use %q for --%s, allowed values are %s", explicit, RuntimeFlag, strings.Join(Runtimes, ", "))
	}

	return nil
}

// ContainerRuntimeEnv names the variable that pins the container engine of
// commands that run in a container.
const ContainerRuntimeEnv = "SHOPWARE_CLI_CONTAINER_RUNTIME"

// ContainerRuntimes lists the container engines, in the order they are
// preferred when none is pinned.
var ContainerRuntimes = []string{RuntimeDocker, RuntimePodman}

// SelectRuntime decides where commands run and logs the decision for
// --verbose. The explicit runtime is the value of --runtime and wins over the
// configured environment type. Any other explicit value and any other
// environment type run on the host.
//
// The engine of a configured Docker environment is the one pinned in
// ContainerRuntimeEnv, then the one pinned in the project config, then the
// first installed one of ContainerRuntimes. Without any installed engine it
// is Docker, whose start fails with a hint.
//
// In a CI environment a configured Docker environment runs on the host,
// because pipelines ran the commands there before containers existed. The
// explicit runtime and ContainerRuntimeEnv select a container there as well.
func SelectRuntime(ctx context.Context, explicit, configured, pinned string) (string, error) {
	selected, reason, err := selectRuntime(explicit, configured, pinned)
	if err != nil {
		return "", err
	}

	logging.FromContext(ctx).Debugf("Selected the %s runtime (%s)", selected, reason)

	return selected, nil
}

// selectRuntime returns the runtime together with the reason for it.
func selectRuntime(explicit, configured, pinned string) (selected, reason string, err error) {
	switch {
	case explicit != "":
		if !slices.Contains(ContainerRuntimes, explicit) {
			explicit = RuntimeLocal
		}

		return explicit, "--" + RuntimeFlag, nil
	case configured != RuntimeDocker:
		return RuntimeLocal, "the environment is not of type " + RuntimeDocker, nil
	}

	if fromEnv := os.Getenv(ContainerRuntimeEnv); fromEnv != "" {
		return pinnedRuntime(fromEnv, ContainerRuntimeEnv)
	}

	if system.IsCIEnvironment(os.Getenv) {
		return RuntimeLocal, "CI environment, select a container with --" + RuntimeFlag + " or " + ContainerRuntimeEnv, nil
	}

	if pinned != "" {
		return pinnedRuntime(pinned, "\"container.runtime\" in the project config")
	}

	for _, engine := range ContainerRuntimes {
		if _, err := exec.LookPath(engine); err == nil {
			return engine, "first installed engine of " + strings.Join(ContainerRuntimes, ", "), nil
		}
	}

	return RuntimeDocker, "no container engine is installed", nil
}

// pinnedRuntime returns the pinned engine when it is a container engine. The
// source names where it is pinned.
func pinnedRuntime(pinned, source string) (selected, reason string, err error) {
	if !slices.Contains(ContainerRuntimes, pinned) {
		return "", "", fmt.Errorf("cannot use %q from %s, allowed values are %s", pinned, source, strings.Join(ContainerRuntimes, ", "))
	}

	return pinned, source, nil
}
