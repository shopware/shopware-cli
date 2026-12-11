package orchestration

import (
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/userconfig"
)

// cliSettingPrefix is the prefix of the CLI's own settings. A container gets
// all of them except those in hostOnlyEnv.
const cliSettingPrefix = "SHOPWARE_"

// hostOnlyEnv lists CLI settings that only make sense on the host, because
// they name a host path or the image.
var hostOnlyEnv = []string{CLIImageEnv, userconfig.PathEnv, "SHOPWARE_CLI_TOOLS_DIR", "SHOPWARE_CLI_CACHE_DIR"}

// passedEnv lists the other host variables a container gets. Each one is read
// by the CLI or by a tool it starts.
var passedEnv = slices.Concat(
	system.CIEnvVars,
	[]string{
		"PROJECT_ROOT",
		composerAuthEnv,
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	},
)

// hostBoundEnv lists variables that describe the host itself. A container
// never gets them, even when a config file refers to them.
var hostBoundEnv = []string{"PATH", "PWD", "TMPDIR"}

// containerEnv returns the default environment of a container and the names
// of the host variables that had to be skipped.
func containerEnv() (env map[string]string, skipped []string) {
	env = hostEnv()
	skipped = dropUnpassable(env)

	env["HOME"] = containerHome
	env["COMPOSER_HOME"] = composerHome
	env[InCLIImageEnv] = "1"
	// Always set, otherwise the CLI would look for a config in the shared
	// container home.
	env[userconfig.PathEnv] = containerUserConfig
	// The host CLI already checks for updates.
	env["SHOPWARE_CLI_NO_UPDATE_NOTIFICATION"] = "true"

	maps.Copy(env, trackingEnv())

	return env, skipped
}

// hostEnv returns the host variables a container gets. They include the
// variables that config files read so far refer to, so the CLI in the
// container expands the same values. TZ is set to the host's timezone and
// COMPOSER_AUTH is put on one line.
func hostEnv() map[string]string {
	env := map[string]string{}
	referenced := system.ExpandedEnvNames()

	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")

		if slices.Contains(hostOnlyEnv, name) || slices.Contains(hostBoundEnv, name) {
			continue
		}

		isSetting := strings.HasPrefix(name, cliSettingPrefix)
		if isSetting || slices.Contains(referenced, name) || slices.Contains(passedEnv, name) {
			env[name] = value
		}
	}

	if zone := hostTimezone(); zone != "" {
		env["TZ"] = zone
	}

	compactComposerAuth(env)

	return env
}

// dropUnpassable removes variables that cannot be passed to a container,
// such as multi-line values, and returns their names.
func dropUnpassable(env map[string]string) []string {
	var dropped []string

	for name, value := range env {
		if runtime.CheckContainerEnv(name, value) != nil {
			delete(env, name)
			dropped = append(dropped, name)
		}
	}

	slices.Sort(dropped)

	return dropped
}

// trackingEnv makes the CLI in the container report as the host's user. It
// disables telemetry there when it is disabled on the host.
func trackingEnv() map[string]string {
	user := tracking.UserID()
	if user == "" {
		return map[string]string{"DO_NOT_TRACK": "1"}
	}

	return map[string]string{tracking.UserIDEnv: user, tracking.RuntimeEnv: RuntimeDocker}
}

// hostTimezone returns the host's timezone, or "" when it is unknown. The
// container uses it so timestamps match.
func hostTimezone() string {
	if zone := os.Getenv("TZ"); zone != "" {
		return zone
	}

	link, err := os.Readlink("/etc/localtime")
	if err != nil {
		return ""
	}

	_, zone, _ := strings.Cut(link, "zoneinfo/")

	return zone
}
