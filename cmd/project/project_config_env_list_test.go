package project

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func setupEnvCmdProject(t *testing.T, content string) string {
	t.Helper()

	root := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(root, "composer.json"), `{"require":{"shopware/core":"~6.6.0"}}`)
	configPath := filepath.Join(root, ".config", "shopware-project.yml")
	testhelper.WriteFile(t, configPath, content)

	t.Setenv("PROJECT_ROOT", root)
	t.Setenv("SHOPWARE_CLI_CACHE_DIR", t.TempDir())

	prevConfigPath := projectConfigPath
	prevEnvName := environmentName
	projectConfigPath = configPath
	environmentName = ""
	t.Cleanup(func() {
		projectConfigPath = prevConfigPath
		environmentName = prevEnvName
	})

	return configPath
}

func resetCommandFlags(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	t.Cleanup(func() {
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
	})
}

func TestListRefreshLegacyLocal(t *testing.T) {
	path := setupEnvCmdProject(t, `compatibility_date: "2026-01-01"
url: https://shop.example.com
`)
	cmd := projectConfigEnvListCmd
	resetCommandFlags(t, cmd)
	cmd.SetContext(system.WithInteraction(t.Context(), false))
	var out bytes.Buffer
	cmd.SetOut(&out)
	t.Cleanup(func() { cmd.SetOut(nil) })
	require.NoError(t, cmd.Flags().Parse([]string{"--refresh", "--format", "json"}))
	require.NoError(t, cmd.RunE(cmd, nil))
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "local", rows[0]["name"])
	assert.Equal(t, "ready", rows[0]["status"])
	assert.NotNil(t, rows[0]["tested_at"])
	project, err := environment.ReadProject(t.Context(), path)
	require.NoError(t, err)
	assert.Equal(t, []string{"local"}, project.Names())
	status, tested, _ := project.Store.Lookup("local", project.Config.Environments["local"])
	assert.True(t, tested)
	assert.True(t, status.Ready)
}

func TestListRefreshReportsFailedChecksAsJSON(t *testing.T) {
	setupEnvCmdProject(t, `compatibility_date: "2026-01-01"
environments:
  broken:
    type: local
  dev:
    type: local
    url: https://shop.example.com
`)
	cmd := projectConfigEnvListCmd
	resetCommandFlags(t, cmd)
	cmd.SetContext(system.WithInteraction(t.Context(), false))
	var out bytes.Buffer
	cmd.SetOut(&out)
	t.Cleanup(func() { cmd.SetOut(nil) })
	require.NoError(t, cmd.Flags().Parse([]string{"--refresh", "--format", "json"}))
	require.NoError(t, cmd.RunE(cmd, nil))
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &rows))
	require.Len(t, rows, 2)
	byName := map[string]map[string]any{}
	for _, row := range rows {
		byName[row["name"].(string)] = row
	}
	assert.Equal(t, "ready", byName["dev"]["status"])
	assert.Equal(t, "not_ready", byName["broken"]["status"])
	assert.Equal(t, "url missing", byName["broken"]["last_test"])
}
