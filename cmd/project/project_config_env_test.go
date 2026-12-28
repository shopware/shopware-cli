package project

import (
	"bytes"
	"os"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func TestProjectConfigEnvEditRejectsSSHFlagsForNonSSHEnvironment(t *testing.T) {
	const initial = `compatibility_date: "2026-01-01"
environments:
  local:
    type: local
    url: http://localhost:8000
`

	for name, args := range map[string][]string{
		"host":          {"--host", "example.com"},
		"directory":     {"--directory", "/srv/shop/current"},
		"user":          {"--user", "deploy"},
		"port":          {"--port", "2222"},
		"identity-file": {"--identity-file", "~/.ssh/id_ed25519"},
		"php-binary":    {"--php-binary", "/usr/bin/php8.3"},
	} {
		t.Run(name, func(t *testing.T) {
			configPath := setupEnvCmdProject(t, initial)
			resetCommandFlags(t, projectConfigEnvEditCmd)

			require.NoError(t, projectConfigEnvEditCmd.Flags().Parse(args))
			projectConfigEnvEditCmd.SetContext(system.WithInteraction(t.Context(), false))

			err := projectConfigEnvEditCmd.RunE(projectConfigEnvEditCmd, []string{"local"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "SSH settings cannot be changed on a local environment")

			after, readErr := os.ReadFile(configPath)
			require.NoError(t, readErr)
			assert.Equal(t, initial, string(after))
		})
	}

	t.Run("url and name edits remain allowed on local", func(t *testing.T) {
		configPath := setupEnvCmdProject(t, initial)
		resetCommandFlags(t, projectConfigEnvEditCmd)

		require.NoError(t, projectConfigEnvEditCmd.Flags().Parse([]string{"--url", "http://localhost:8080", "--name", "dev"}))
		projectConfigEnvEditCmd.SetContext(system.WithInteraction(t.Context(), false))

		require.NoError(t, projectConfigEnvEditCmd.RunE(projectConfigEnvEditCmd, []string{"local"}))

		cfg, err := shop.ReadConfig(t.Context(), configPath, false)
		require.NoError(t, err)
		assert.NotContains(t, cfg.Environments, "local")
		require.Contains(t, cfg.Environments, "dev")
		assert.Equal(t, "http://localhost:8080", cfg.Environments["dev"].URL)
	})
}

func TestProjectConfigEnvRemoveRejectsLocalOverride(t *testing.T) {
	const initial = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    url: https://staging.example.com
    ssh:
      host: staging.example.com
      directory: /srv/shop/current
`
	configPath := setupEnvCmdProject(t, initial)
	localPath := shop.LocalConfigFileName(configPath)
	testhelper.WriteFile(t, localPath, `environments:
  staging:
    type: ssh
    url: https://local-staging.example.com
    ssh:
      host: local-staging.example.com
      directory: /srv/local/current
`)

	resetCommandFlags(t, projectConfigEnvRemoveCmd)
	require.NoError(t, projectConfigEnvRemoveCmd.Flags().Parse([]string{"--force"}))
	projectConfigEnvRemoveCmd.SetContext(system.WithInteraction(t.Context(), false))

	err := projectConfigEnvRemoveCmd.RunE(projectConfigEnvRemoveCmd, []string{"staging"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), localPath)

	after, readErr := os.ReadFile(configPath)
	require.NoError(t, readErr)
	assert.Equal(t, initial, string(after))
}

func TestEnvWizardSaveMovesNotReadyMarkerOnRename(t *testing.T) {
	const initial = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    url: https://staging.example.com
    ssh:
      host: staging.example.com
      directory: /srv/shop/current
`
	configPath := setupEnvCmdProject(t, initial)
	project, err := environment.ReadProject(t.Context(), configPath)
	require.NoError(t, err)
	env, err := project.Config.ResolveEnvironment("staging")
	require.NoError(t, err)
	require.NoError(t, project.Store.Record(env, environment.Result{
		Name:   "staging",
		Ready:  false,
		Reason: "unreachable",
	}))

	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetContext(t.Context())

	wizard := newEnvWizard(cmd, configPath)
	wizard.notReady["staging"] = true

	renamed, err := wizard.save(project, "staging", shop.EnvironmentChange{Name: new("preprod")})
	require.NoError(t, err)
	assert.Equal(t, "preprod", renamed)
	assert.False(t, wizard.notReady["staging"])
	assert.True(t, wizard.notReady["preprod"])
	assert.ErrorIs(t, wizard.direct(nil), errEnvNotReady)
}
