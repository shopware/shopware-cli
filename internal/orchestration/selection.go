package orchestration

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

const (
	// RuntimeLocal runs commands on the host.
	RuntimeLocal = "local"
	// RuntimeDocker runs commands in containers.
	RuntimeDocker = "docker"
)

// RuntimeFlag is the name of the flag that selects the runtime of a command.
const RuntimeFlag = "runtime"

// Runtimes lists the values a user can select explicitly.
var Runtimes = []string{RuntimeLocal, RuntimeDocker}

// ValidateRuntime rejects an explicit selection that is not one of Runtimes.
// An empty selection is valid and leaves the choice to the configuration.
func ValidateRuntime(explicit string) error {
	if explicit != "" && !slices.Contains(Runtimes, explicit) {
		return fmt.Errorf("cannot use %q for --%s, allowed values are %s", explicit, RuntimeFlag, strings.Join(Runtimes, ", "))
	}

	return nil
}

// SelectRuntime decides where commands run. An explicit selection wins over
// the configured environment type. Everything but a selection of Docker runs
// on the host.
func SelectRuntime(explicit, configured string) string {
	if cmp.Or(explicit, configured) == RuntimeDocker {
		return RuntimeDocker
	}

	return RuntimeLocal
}
