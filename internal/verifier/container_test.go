package verifier

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/logging"
)

func TestWrappedQARunFailsSilentlyAfterTheCLIReported(t *testing.T) {
	require.NoError(t, wrappedQAResult(0))

	var silent logging.SilenceError
	require.ErrorAs(t, wrappedQAResult(1), &silent)

	err := wrappedQAResult(137)
	require.Error(t, err)
	assert.NotErrorAs(t, err, &silent)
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

func TestProjectContainerSelection(t *testing.T) {
	const dockerEnvironment = "environments:\n  local:\n    type: docker\n"

	for name, tc := range map[string]struct {
		config, environment, explicit string
		wantPHP                       string
		wantSelected                  bool
	}{
		"nothing selects a container":            {},
		"the flag selects it without a config":   {explicit: "docker", wantSelected: true},
		"the environment selects it":             {config: dockerEnvironment, wantSelected: true},
		"the flag wins over the environment":     {config: dockerEnvironment, explicit: "local"},
		"another environment stays local":        {config: dockerEnvironment + "  staging:\n    type: local\n", environment: "staging"},
		"an unknown environment stays local":     {config: dockerEnvironment, environment: "nope"},
		"a broken config stays local":            {config: "environments: [", wantSelected: false},
		"the PHP version of the project is used": {config: "php_version: '8.4'\n" + dockerEnvironment, wantPHP: "8.4", wantSelected: true},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectWithConfig(t, tc.config)

			phpVersion, selected, err := projectContainerSelection(t.Context(), project, "", tc.environment, tc.explicit)

			require.NoError(t, err)
			assert.Equal(t, tc.wantSelected, selected)
			assert.Equal(t, tc.wantPHP, phpVersion)
		})
	}
}

func TestProjectContainerSelectionFailsForAnExplicitContainerItCannotSelect(t *testing.T) {
	for name, config := range map[string]string{
		"broken config":           "environments: [",
		"unsupported PHP version": "php_version: 'abc'\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, selected, err := projectContainerSelection(t.Context(), projectWithConfig(t, config), "", "", "docker")

			require.Error(t, err)
			assert.True(t, selected)
		})
	}
}

func TestACLIInItsImageStartsNoContainer(t *testing.T) {
	t.Setenv(orchestration.InCLIImageEnv, "1")

	done, err := RunExtensionInContainer(t.Context(), "docker", t.TempDir(), nil)

	require.NoError(t, err)
	assert.False(t, done)

	done, err = RunProjectInContainer(t.Context(), "docker", projectWithConfig(t, ""), "", "", nil)

	require.NoError(t, err)
	assert.False(t, done)
}

func TestAContainerThatCannotBeSelectedReportsAsAWrappedRun(t *testing.T) {
	t.Setenv(orchestration.InCLIImageEnv, "")

	done, err := RunProjectInContainer(t.Context(), "docker", projectWithConfig(t, "environments: ["), "", "", nil)

	require.Error(t, err)
	assert.True(t, done)
	assert.Equal(t, tracking.EventCommandWrapper, tracking.CommandEvent())
}

func TestAWrappedCLIStartsThroughTheProgramEntrypointOfItsImage(t *testing.T) {
	// Keep the options away from the developer's home and caches.
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "SHOPWARE_CLI_CACHE_DIR", "COMPOSER_HOME"} {
		t.Setenv(name, t.TempDir())
	}

	source := t.TempDir()

	options, err := wrappedContainerOptions(t.Context(), "", source, source)
	require.NoError(t, err)

	assert.Equal(t, orchestration.CLIImageProgramEntrypoint(), options.Entrypoint)
}
