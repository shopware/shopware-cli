package shop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
)

func TestToolPHPVersion(t *testing.T) {
	dockerPHP := func(version string) *ConfigDocker {
		return &ConfigDocker{PHP: &ConfigDockerPHP{Version: version}}
	}

	for name, tc := range map[string]struct {
		config     Config
		phpVersion string
	}{
		"nothing configured":                   {config: Config{}},
		"project PHP version":                  {config: Config{PHPVersion: "8.2"}, phpVersion: "8.2"},
		"project PHP version wins":             {config: Config{PHPVersion: "8.2", Docker: dockerPHP("8.4")}, phpVersion: "8.2"},
		"Docker setup without PHP version":     {config: Config{PHPVersion: "8.2", Docker: dockerPHP("")}, phpVersion: "8.2"},
		"Docker setup without PHP settings":    {config: Config{PHPVersion: "8.2", Docker: &ConfigDocker{}}, phpVersion: "8.2"},
		"Docker PHP version without a project": {config: Config{Docker: dockerPHP("8.5")}, phpVersion: "8.5"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.phpVersion, tc.config.ToolPHPVersion())
		})
	}
}

func TestReadContainerSettings(t *testing.T) {
	const dockerEnvironment = "environments:\n  local:\n    type: docker\n"

	for name, tc := range map[string]struct {
		config, environment string
		expected            orchestration.ProjectSettings
	}{
		"no config":             {expected: orchestration.ProjectSettings{EnvironmentType: "local"}},
		"docker environment":    {config: dockerEnvironment, expected: orchestration.ProjectSettings{EnvironmentType: "docker"}},
		"another environment":   {config: dockerEnvironment + "  staging:\n    type: local\n", environment: "staging", expected: orchestration.ProjectSettings{EnvironmentType: "local"}},
		"unknown environment":   {config: dockerEnvironment, environment: "nope"},
		"pinned engine":         {config: "container:\n  runtime: podman\n" + dockerEnvironment, expected: orchestration.ProjectSettings{EnvironmentType: "docker", PinnedRuntime: "podman"}},
		"PHP version":           {config: "php_version: '8.4'\n" + dockerEnvironment, expected: orchestration.ProjectSettings{EnvironmentType: "docker", PHPVersion: "8.4"}},
		"PHP version of Docker": {config: "docker:\n  php:\n    version: '8.3'\n", expected: orchestration.ProjectSettings{EnvironmentType: "local", PHPVersion: "8.3"}},
	} {
		t.Run(name, func(t *testing.T) {
			settings, err := ReadContainerSettings(t.Context(), projectWithConfig(t, tc.config), "", tc.environment)

			require.NoError(t, err)
			assert.Equal(t, tc.expected, settings)
		})
	}
}

func TestReadContainerSettingsReportsWhatItCannotUse(t *testing.T) {
	t.Run("unreadable config", func(t *testing.T) {
		settings, err := ReadContainerSettings(t.Context(), projectWithConfig(t, "environments: ["), "", "")

		require.Error(t, err)
		assert.Empty(t, settings)
	})

	t.Run("unsupported PHP version keeps the selection", func(t *testing.T) {
		config := "php_version: 'abc'\nenvironments:\n  local:\n    type: docker\n"

		settings, err := ReadContainerSettings(t.Context(), projectWithConfig(t, config), "", "")

		require.Error(t, err)
		assert.Equal(t, orchestration.ProjectSettings{EnvironmentType: "docker"}, settings)
	})
}

// projectWithConfig returns a project directory with this project config.
func projectWithConfig(t *testing.T, config string) string {
	t.Helper()

	project := t.TempDir()
	if config != "" {
		require.NoError(t, os.MkdirAll(filepath.Join(project, ".config"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(project, ".config", "shopware-project.yml"), []byte(config), 0o600))
	}

	return project
}
