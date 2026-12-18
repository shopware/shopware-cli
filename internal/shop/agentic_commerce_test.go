package shop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSupportsAgenticCommerce(t *testing.T) {
	t.Parallel()

	tests := []struct {
		version string
		want    bool
	}{
		{version: "6.6.10.0", want: false},
		{version: "6.7.12.0", want: false},
		{version: "6.7.16.2", want: false},
		{version: "6.7.17.0", want: true},
		{version: "6.7.17.1", want: true},
		{version: "6.7.20.0", want: true},
		{version: "6.8.0.0-rc1", want: false},
		{version: "6.8.0.0", want: false},
		{version: "dev-trunk", want: false},
		{version: "latest", want: false},
	}

	for _, test := range tests {
		t.Run(test.version, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, test.want, SupportsAgenticCommerce(test.version))
		})
	}
}

func TestEnableAgenticCommerceOnInstall(t *testing.T) {
	t.Parallel()

	t.Run("adds the install hook to a config without deployment settings", func(t *testing.T) {
		t.Parallel()
		cfg := NewConfig()

		cfg.EnableAgenticCommerceOnInstall()

		require.NotNil(t, cfg.ConfigDeployment)
		assert.Equal(t, []ConfigDeploymentHookStep{{Script: "bin/console sales-channel:file:enable --all"}}, cfg.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps)
	})

	t.Run("keeps existing deployment settings", func(t *testing.T) {
		t.Parallel()
		cfg := NewConfig()
		cfg.ConfigDeployment = &ConfigDeployment{
			OpenSearch: &ConfigDeploymentOpenSearch{IndexOnInstall: true},
		}
		cfg.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps = []ConfigDeploymentHookStep{{Script: "bin/console cache:clear"}}

		cfg.EnableAgenticCommerceOnInstall()

		assert.True(t, cfg.ConfigDeployment.OpenSearch.IndexOnInstall)
		assert.Equal(t, []ConfigDeploymentHookStep{
			{Script: "bin/console cache:clear"},
			{Script: "bin/console sales-channel:file:enable --all"},
		}, cfg.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps)
	})

	t.Run("written config keeps extension management enabled", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := NewConfig()
		cfg.EnableAgenticCommerceOnInstall()

		require.NoError(t, WriteConfig(cfg, tmpDir))

		configPath := filepath.Join(tmpDir, ".config/shopware-project.yml")
		written, err := os.ReadFile(configPath)
		require.NoError(t, err)
		assert.NotContains(t, string(written), "extension-management")

		read, err := ReadConfig(t.Context(), configPath, false)
		require.NoError(t, err)
		require.NotNil(t, read.ConfigDeployment)
		assert.Nil(t, read.ConfigDeployment.ExtensionManagement.Enabled)
		assert.Equal(t, []ConfigDeploymentHookStep{{Script: "bin/console sales-channel:file:enable --all"}}, read.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps)
	})
}
