package orchestration_test

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/cliversion"
	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/userconfig"
)

// isolateHost points the home, the cache and Composer's home at empty
// directories.
func isolateHost(t *testing.T) {
	t.Helper()

	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "SHOPWARE_CLI_CACHE_DIR", "COMPOSER_HOME"} {
		t.Setenv(name, t.TempDir())
	}
}

// defaults returns the default container options.
func defaults(t *testing.T, phpVersion string) runtime.ContainerOptions {
	t.Helper()

	options, err := orchestration.DefaultContainerOptions(t.Context(), phpVersion)
	require.NoError(t, err)

	return options
}

// enableTelemetry removes the settings of the developer's host that turn
// telemetry off.
func enableTelemetry(t *testing.T) {
	t.Helper()

	t.Setenv("DO_NOT_TRACK", "")
	require.NoError(t, os.Unsetenv("DO_NOT_TRACK"))
	t.Setenv(userconfig.PathEnv, filepath.Join(t.TempDir(), "none.yaml"))
}

// setCLIVersion replaces the version of the CLI for a test.
func setCLIVersion(t *testing.T, version string) {
	t.Helper()

	previous := cliversion.Version
	cliversion.Version = version

	t.Cleanup(func() { cliversion.Version = previous })
}

func TestDefaultImageFollowsTheCLIVersion(t *testing.T) {
	isolateHost(t)

	t.Setenv(orchestration.CLIImageEnv, "")

	setCLIVersion(t, "v1.2.3")
	assert.Equal(t, "ghcr.io/shopware/shopware-cli:1.2.3-php-8.4", defaults(t, "8.4").Image)

	setCLIVersion(t, "dev")
	assert.Equal(t, "shopware-cli:dev-php-8.3", defaults(t, "").Image)

	t.Setenv(orchestration.CLIImageEnv, "own:image")
	assert.Equal(t, "own:image", defaults(t, "8.4").Image)
}

func TestInCLIImageFollowsTheMarker(t *testing.T) {
	t.Setenv(orchestration.InCLIImageEnv, "")
	assert.False(t, orchestration.InCLIImage())

	t.Setenv(orchestration.InCLIImageEnv, "1")
	assert.True(t, orchestration.InCLIImage())
}

func TestDefaultsPrepareTheImageAndMarkTheContainer(t *testing.T) {
	isolateHost(t)

	options := defaults(t, "")

	assert.Equal(t, orchestration.CLIImageProgramEntrypoint(), options.Entrypoint, "programs of the image start by their name")
	assert.Equal(t, "1", options.Env[orchestration.InCLIImageEnv])
	assert.Equal(t, "true", options.Env["SHOPWARE_CLI_NO_UPDATE_NOTIFICATION"])
}

func TestDefaultsCarryTheSettingsOfTheHost(t *testing.T) {
	isolateHost(t)

	enableTelemetry(t)
	t.Setenv("PROJECT_ROOT", "/project")
	t.Setenv("GITLAB_CI", "true")
	t.Setenv("TERM", "xterm")
	t.Setenv("TZ", "Europe/Berlin")
	t.Setenv("SHOPWARE_CLI_QA_TIMEOUT", "5m")
	t.Setenv("SHOPWARE_CLI_TOOLS_DIR", "/host/tools")
	t.Setenv("SHOPWARE_NOTE", "first\nsecond")
	t.Setenv("SHOPWARE_HUGE", strings.Repeat("x", 70_000))

	env := defaults(t, "").Env

	assert.Equal(t, "5m", env["SHOPWARE_CLI_QA_TIMEOUT"])
	assert.Equal(t, "/project", env["PROJECT_ROOT"])
	assert.Equal(t, "true", env["GITLAB_CI"])
	assert.Equal(t, "Europe/Berlin", env["TZ"])
	assert.NotContains(t, env, "TERM", "only variables the CLI or its tools read are passed")
	assert.NotContains(t, env, "SHOPWARE_CLI_TOOLS_DIR", "a path of the host means nothing in the container")
	assert.NotContains(t, env, "SHOPWARE_NOTE", "a value with several lines cannot be passed")
	assert.NotContains(t, env, "SHOPWARE_HUGE", "a value of this size cannot be passed")
}

func TestDefaultsTrackAsTheUserOfTheHost(t *testing.T) {
	isolateHost(t)

	enableTelemetry(t)

	env := defaults(t, "").Env

	assert.NotContains(t, env, "DO_NOT_TRACK")
	assert.NotEmpty(t, env[tracking.UserIDEnv])
	assert.Equal(t, tracking.UserID(), env[tracking.UserIDEnv])
	assert.Equal(t, "docker", env[tracking.RuntimeEnv])
}

func TestDefaultsDoNotTrackWhenTheHostDoesNot(t *testing.T) {
	isolateHost(t)

	t.Run("opt-out variable", func(t *testing.T) {
		t.Setenv("DO_NOT_TRACK", "")

		env := defaults(t, "").Env

		assert.Equal(t, "1", env["DO_NOT_TRACK"])
		assert.NotContains(t, env, tracking.UserIDEnv)
	})

	t.Run("user config", func(t *testing.T) {
		enableTelemetry(t)

		config := filepath.Join(t.TempDir(), "config.yaml")
		require.NoError(t, os.WriteFile(config, []byte("telemetry: false\n"), 0o600))
		t.Setenv(userconfig.PathEnv, config)

		env := defaults(t, "").Env

		assert.Equal(t, "1", env["DO_NOT_TRACK"])
		assert.NotContains(t, env, tracking.UserIDEnv)
	})
}

func TestDefaultsShareTheUserConfigOfTheHost(t *testing.T) {
	isolateHost(t)

	t.Setenv(userconfig.PathEnv, filepath.Join(t.TempDir(), "none.yaml"))

	options := defaults(t, "")
	inContainer := options.Env[userconfig.PathEnv]
	assert.NotEmpty(t, inContainer, "without the path the CLI would read a config from the home all runs share")

	for _, mount := range options.Mounts {
		assert.NotEqual(t, inContainer, mount.Target)
	}

	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, []byte("telemetry: false\n"), 0o600))
	t.Setenv(userconfig.PathEnv, config)

	resolved, err := filepath.EvalSymlinks(config)
	require.NoError(t, err)

	assert.Contains(t, defaults(t, "").Mounts, runtime.ContainerMount{Source: resolved, Target: inContainer, ReadOnly: true})
}

func TestDefaultsKeepTheHomeInTheUsersCacheDirectory(t *testing.T) {
	isolateHost(t)

	cache := t.TempDir()
	t.Setenv("SHOPWARE_CLI_CACHE_DIR", cache)

	options := defaults(t, "")

	home, err := filepath.EvalSymlinks(filepath.Join(cache, "container-home"))
	require.NoError(t, err)
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: home, Target: options.Env["HOME"]})
	assert.Equal(t, options.Env["HOME"]+"/.composer", options.Env["COMPOSER_HOME"], "Composer keeps its cache too")
}

func TestDefaultsPassComposerCredentialsOfTheVariableOnOneLine(t *testing.T) {
	isolateHost(t)

	t.Setenv("COMPOSER_AUTH", "{\n  \"bearer\": {\"repo.example\": \"token\"}\n}\n")
	assert.Equal(t, `{"bearer":{"repo.example":"token"}}`, defaults(t, "").Env["COMPOSER_AUTH"])

	t.Setenv("COMPOSER_AUTH", "no\njson")
	assert.NotContains(t, defaults(t, "").Env, "COMPOSER_AUTH")
}

func TestDefaultsMountComposerCredentialsOfTheHostReadOnly(t *testing.T) {
	isolateHost(t)

	cache := t.TempDir()
	t.Setenv("SHOPWARE_CLI_CACHE_DIR", cache)
	hostHome := t.TempDir()
	t.Setenv("COMPOSER_HOME", hostHome)
	t.Setenv("COMPOSER_AUTH", "")
	require.NoError(t, os.Unsetenv("COMPOSER_AUTH"))

	credentials := filepath.Join(hostHome, "auth.json")
	require.NoError(t, os.WriteFile(credentials, []byte("{}"), 0o600))
	credentials, err := filepath.EvalSymlinks(credentials)
	require.NoError(t, err)

	options := defaults(t, "")
	target := path.Join(options.Env["COMPOSER_HOME"], "auth.json")

	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: credentials, Target: target, ReadOnly: true})
	assert.NotContains(t, options.Env, "COMPOSER_AUTH", "the file is not passed as a variable")

	mountPoint := filepath.Join(cache, "container-home", ".composer", "auth.json")
	assert.FileExists(t, mountPoint)

	require.NoError(t, os.Remove(credentials))

	for _, mount := range defaults(t, "").Mounts {
		assert.NotEqual(t, target, mount.Target)
	}
	assert.NoFileExists(t, mountPoint, "a mount point without credentials would read as an empty auth.json")
}

func TestDefaultsMountComposerCredentialsOfARelativeComposerHome(t *testing.T) {
	isolateHost(t)

	directory := t.TempDir()
	t.Chdir(directory)
	t.Setenv("COMPOSER_HOME", "credentials")
	t.Setenv("COMPOSER_AUTH", "")
	require.NoError(t, os.Unsetenv("COMPOSER_AUTH"))

	credentials := filepath.Join(directory, "credentials", "auth.json")
	require.NoError(t, os.Mkdir(filepath.Dir(credentials), 0o700))
	require.NoError(t, os.WriteFile(credentials, []byte("{}"), 0o600))
	credentials, err := filepath.EvalSymlinks(credentials)
	require.NoError(t, err)

	options := defaults(t, "")

	assert.Contains(t, options.Mounts, runtime.ContainerMount{
		Source: credentials, Target: path.Join(options.Env["COMPOSER_HOME"], "auth.json"), ReadOnly: true,
	})
}

func TestDefaultsReplaceWhatAContainerLeftInPlaceOfTheMountPoint(t *testing.T) {
	isolateHost(t)

	outside := t.TempDir()
	victim := filepath.Join(outside, "auth.json")
	require.NoError(t, os.WriteFile(victim, []byte("{}"), 0o600))

	for name, plant := range map[string]func(t *testing.T, home string){
		"a link out of the home in place of Composer's home": func(t *testing.T, home string) {
			t.Helper()
			require.NoError(t, os.Symlink(outside, filepath.Join(home, ".composer")))
		},
		"a file in place of Composer's home": func(t *testing.T, home string) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(home, ".composer"), nil, 0o600))
		},
		"a directory in place of the mount point": func(t *testing.T, home string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(filepath.Join(home, ".composer", "auth.json", "sub"), 0o700))
		},
		"a link out of the home in place of the mount point": func(t *testing.T, home string) {
			t.Helper()
			require.NoError(t, os.Mkdir(filepath.Join(home, ".composer"), 0o700))
			require.NoError(t, os.Symlink(filepath.Join(outside, "new.json"), filepath.Join(home, ".composer", "auth.json")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			cache := t.TempDir()
			t.Setenv("SHOPWARE_CLI_CACHE_DIR", cache)

			hostHome := t.TempDir()
			t.Setenv("COMPOSER_HOME", hostHome)
			require.NoError(t, os.WriteFile(filepath.Join(hostHome, "auth.json"), []byte("{}"), 0o600))

			home := filepath.Join(cache, "container-home")
			require.NoError(t, os.MkdirAll(home, 0o700))
			plant(t, home)

			defaults(t, "")

			info, err := os.Lstat(filepath.Join(home, ".composer", "auth.json"))
			require.NoError(t, err)
			assert.True(t, info.Mode().IsRegular(), "the mount point is an empty file again")
			assert.Equal(t, []string{"auth.json"}, names(t, outside), "nothing outside of the home changed")
			assert.FileExists(t, victim)
		})
	}
}

// names returns the names of the entries in directory.
func names(t *testing.T, directory string) []string {
	t.Helper()

	entries, err := os.ReadDir(directory)
	require.NoError(t, err)

	found := make([]string, 0, len(entries))
	for _, entry := range entries {
		found = append(found, entry.Name())
	}

	return found
}

func TestDefaultsPassVariablesAConfigFileRefersTo(t *testing.T) {
	isolateHost(t)
	t.Setenv("ACME_DATABASE_PASSWORD", "secret")
	t.Setenv("ACME_UNRELATED", "value")

	system.ExpandEnv("password: ${ACME_DATABASE_PASSWORD}\npath: ${PATH}\n")

	env := defaults(t, "").Env

	assert.Equal(t, "secret", env["ACME_DATABASE_PASSWORD"])
	assert.NotContains(t, env, "ACME_UNRELATED")
	assert.NotContains(t, env, "PATH", "the container keeps its own search path")
}
