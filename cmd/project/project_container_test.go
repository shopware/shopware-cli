package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
)

func TestContainerSettingsReportAnUnreadableConfigOnlyForAnExplicitContainer(t *testing.T) {
	project := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".config"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(project, ".config", "shopware-project.yml"), []byte("environments: ["), 0o600))

	for explicit, reported := range map[string]bool{
		"":                          false,
		orchestration.RuntimeLocal:  false,
		orchestration.RuntimeDocker: true,
		orchestration.RuntimePodman: true,
	} {
		t.Run("runtime "+explicit, func(t *testing.T) {
			settings, err := containerSettings(t.Context(), project, explicit)

			assert.Empty(t, settings)
			assert.Equal(t, reported, err != nil, "error: %v", err)
		})
	}
}

func TestContainerSettingsOfAReadableConfig(t *testing.T) {
	project := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".config"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(project, ".config", "shopware-project.yml"),
		[]byte("php_version: '8.4'\nenvironments:\n  local:\n    type: docker\n"), 0o600,
	))

	settings, err := containerSettings(t.Context(), project, orchestration.RuntimeDocker)

	require.NoError(t, err)
	assert.Equal(t, orchestration.ProjectSettings{EnvironmentType: "docker", PHPVersion: "8.4"}, settings)
}
