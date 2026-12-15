package orchestration

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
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
// offered and preferred.
var ContainerRuntimes = []string{RuntimeDocker, RuntimePodman}

// UndecidedRuntimeError reports that several container engines are installed
// and none is pinned. RunInContainer asks the user when it has a terminal
// and takes the first one otherwise.
type UndecidedRuntimeError struct {
	// Installed are the engines to choose from.
	Installed []string
}

func (e *UndecidedRuntimeError) Error() string {
	return fmt.Sprintf("several container engines are installed (%s)", strings.Join(e.Installed, ", "))
}

// SelectRuntime decides where commands run. The explicit runtime is the value
// of --runtime and wins over the configured environment type. Any other
// explicit value and any other environment type run on the host.
//
// A configured Docker environment names no engine. Its engine is the one
// pinned in ContainerRuntimeEnv, then the one pinned in the project config,
// then the only one that is installed. With several installed engines and no
// pin the result is an UndecidedRuntimeError. Without any installed engine it
// is Docker, whose start fails with a hint.
func SelectRuntime(explicit, configured, pinned string) (string, error) {
	switch {
	case slices.Contains(ContainerRuntimes, explicit):
		return explicit, nil
	case explicit != "" || configured != RuntimeDocker:
		return RuntimeLocal, nil
	}

	if fromEnv := os.Getenv(ContainerRuntimeEnv); fromEnv != "" {
		return pinnedRuntime(fromEnv, ContainerRuntimeEnv)
	}

	if pinned != "" {
		return pinnedRuntime(pinned, "\"container.runtime\" in the project config")
	}

	var installed []string

	for _, engine := range ContainerRuntimes {
		if _, err := exec.LookPath(engine); err == nil {
			installed = append(installed, engine)
		}
	}

	switch len(installed) {
	case 0:
		return RuntimeDocker, nil
	case 1:
		return installed[0], nil
	default:
		return "", &UndecidedRuntimeError{Installed: installed}
	}
}

// pinnedRuntime returns the pinned engine when it is a container engine. The
// source names where it is pinned for the error.
func pinnedRuntime(pinned, source string) (string, error) {
	if !slices.Contains(ContainerRuntimes, pinned) {
		return "", fmt.Errorf("cannot use %q from %s, allowed values are %s", pinned, source, strings.Join(ContainerRuntimes, ", "))
	}

	return pinned, nil
}
