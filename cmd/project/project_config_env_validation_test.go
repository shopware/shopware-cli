package project

import (
	"os"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
)

func TestEnvCommandsRejectInvalidSSHSettings(t *testing.T) {
	const content = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    ssh:
      host: staging.example.com
      directory: /srv/shop
`
	for _, tc := range []struct{ flag, value, reason string }{
		{"--directory", "srv/shop", "absolute path"},
		{"--port", "-1", "ssh.port"},
		{"--port", "65536", "ssh.port"},
	} {
		for _, cmd := range []*cobra.Command{projectConfigEnvAddCmd, projectConfigEnvEditCmd} {
			t.Run(cmd.Name()+tc.flag+tc.value, func(t *testing.T) {
				path := setupEnvCmdProject(t, content)
				resetCommandFlags(t, cmd)
				cmd.SetContext(system.WithInteraction(t.Context(), false))
				name := "staging"
				if cmd == projectConfigEnvAddCmd {
					name = "new"
					require.NoError(t, cmd.Flags().Parse([]string{"--host", "new.example.com", "--directory", "/srv/shop"}))
				}
				require.NoError(t, cmd.Flags().Parse([]string{tc.flag, tc.value}))
				require.ErrorContains(t, cmd.RunE(cmd, []string{name}), tc.reason)
				after, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, content, string(after))
			})
		}
	}
}

func TestEnvEditClearsOverrides(t *testing.T) {
	path := setupEnvCmdProject(t, `compatibility_date: "2026-01-01"
x-defaults: &defaults
  host: shared.example.com
  port: 2222
  directory: /srv/shared
environments:
  staging:
    type: ssh
    ssh:
      <<: *defaults
      host: staging.example.com
      port: 2223
      directory: /srv/staging
`)
	cmd := projectConfigEnvEditCmd
	resetCommandFlags(t, cmd)
	cmd.SetContext(system.WithInteraction(t.Context(), false))
	require.NoError(t, cmd.Flags().Parse([]string{"--host=", "--directory=", "--port=0"}))
	require.NoError(t, cmd.RunE(cmd, []string{"staging"}))
	cfg, err := shop.ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	ssh := cfg.Environments["staging"].SSH
	assert.Equal(t, "shared.example.com", ssh.Host)
	assert.Equal(t, "/srv/shared", ssh.Directory)
	assert.Equal(t, 2222, ssh.Port)
}
