package system

import (
	"os"
	"regexp"
	"slices"
	"sync"
)

var envVarRegex = regexp.MustCompile(`\${\w+}`)

var (
	expandedEnv   = map[string]struct{}{}
	expandedEnvMu sync.Mutex
)

// ExpandEnv replaces every ${NAME} in s with the value of that variable. It
// records the names for ExpandedEnvNames.
func ExpandEnv(s string) string {
	return envVarRegex.ReplaceAllStringFunc(s, func(match string) string {
		name := match[2 : len(match)-1]

		expandedEnvMu.Lock()
		expandedEnv[name] = struct{}{}
		expandedEnvMu.Unlock()

		return os.Getenv(name)
	})
}

// ExpandedEnvNames returns the names of the variables ExpandEnv has replaced
// in this process, such as those a project config refers to.
func ExpandedEnvNames() []string {
	expandedEnvMu.Lock()
	defer expandedEnvMu.Unlock()

	names := make([]string, 0, len(expandedEnv))
	for name := range expandedEnv {
		names = append(names, name)
	}

	slices.Sort(names)

	return names
}
