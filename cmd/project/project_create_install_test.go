package project

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
)

func TestNewProjectConfig(t *testing.T) {
	t.Run("enables OpenSearch indexing on install for Shopware PaaS", func(t *testing.T) {
		cfg := newProjectConfig(&createOptions{
			selectedDeployment: shop.DeploymentShopwarePaaS,
		}, "", "6.7.17.0")

		require.NotNil(t, cfg.ConfigDeployment)
		require.NotNil(t, cfg.ConfigDeployment.OpenSearch)
		assert.True(t, cfg.ConfigDeployment.OpenSearch.IndexOnInstall)
	})

	t.Run("does not add deployment configuration for other deployment methods", func(t *testing.T) {
		cfg := newProjectConfig(&createOptions{
			selectedDeployment: shop.DeploymentContainer,
			useDocker:          true,
		}, "8.4", "6.7.17.0")

		assert.Nil(t, cfg.ConfigDeployment)
		require.NotNil(t, cfg.Docker)
		assert.Equal(t, "8.4", cfg.Docker.PHP.Version)
	})

	t.Run("adds the Agentic Commerce install hook", func(t *testing.T) {
		cfg := newProjectConfig(&createOptions{withAgenticCommerce: true}, "", "6.7.17.0")

		require.NotNil(t, cfg.ConfigDeployment)
		assert.Equal(t, []shop.ConfigDeploymentHookStep{{Script: "bin/console sales-channel:file:enable --all"}}, cfg.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps)
	})

	t.Run("keeps the Shopware PaaS settings next to the Agentic Commerce install hook", func(t *testing.T) {
		cfg := newProjectConfig(&createOptions{
			selectedDeployment:  shop.DeploymentShopwarePaaS,
			withAgenticCommerce: true,
		}, "", "6.7.17.0")

		require.NotNil(t, cfg.ConfigDeployment)
		require.NotNil(t, cfg.ConfigDeployment.OpenSearch)
		assert.True(t, cfg.ConfigDeployment.OpenSearch.IndexOnInstall)
		assert.Len(t, cfg.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps, 1)
	})
}

func TestAgenticCommercePackageAndInstallHookAgree(t *testing.T) {
	for _, version := range []string{"6.6.10.0", "6.7.16.2", "6.7.17.0", "6.8.0.0"} {
		for _, requested := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/requested=%t", version, requested), func(t *testing.T) {
				opts := &createOptions{projectFolder: t.TempDir(), withAgenticCommerce: requested}

				scaffold := newShopwareProjectScaffold(opts, version)
				require.NoError(t, scaffold.WriteComposerJson(t.Context()))

				composerJSON, err := os.ReadFile(filepath.Join(opts.projectFolder, "composer.json"))
				require.NoError(t, err)
				var composer struct {
					Require map[string]string `json:"require"`
				}
				require.NoError(t, json.Unmarshal(composerJSON, &composer))
				_, hasPackage := composer.Require[shop.AgenticCommercePackage]

				cfg := newProjectConfig(opts, "", version)
				hasHook := cfg.ConfigDeployment != nil && len(cfg.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps) > 0

				assert.Equal(t, hasPackage, hasHook)
				assert.Equal(t, requested && shop.SupportsAgenticCommerce(version), hasPackage)
			})
		}
	}
}

func TestPrintCreateSummaryDeploymentHelperNextSteps(t *testing.T) {
	for _, installed := range []bool{false, true} {
		t.Run(fmt.Sprintf("installed=%t", installed), func(t *testing.T) {
			projectFolder := t.TempDir()
			if installed {
				helper := filepath.Join(projectFolder, "vendor", "bin", "shopware-deployment-helper")
				require.NoError(t, os.MkdirAll(filepath.Dir(helper), 0o755))
				require.NoError(t, os.WriteFile(helper, []byte{}, 0o755))
			}

			output, err := captureStdout(func() error {
				printCreateSummary(t.Context(), &createOptions{
					projectFolder: projectFolder,
					interactive:   true,
				})
				return nil
			})
			require.NoError(t, err)

			plain := ansi.Strip(output)
			assert.Equal(t, installed, strings.Contains(plain, inProjectFolder(projectFolder, "vendor/bin/shopware-deployment-helper run")))
		})
	}
}

func TestInProjectFolder(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		folder string
		want   string
	}{
		"current folder needs no cd":      {folder: ".", want: "run"},
		"plain folder stays unquoted":     {folder: "my-shop", want: "cd ./my-shop && run"},
		"absolute path stays unquoted":    {folder: "/srv/shops/my-shop", want: "cd /srv/shops/my-shop && run"},
		"folder with a space is quoted":   {folder: "my shop", want: "cd './my shop' && run"},
		"single quote is escaped":         {folder: "it's", want: `cd './it'\''s' && run`},
		"leading hyphen is not an option": {folder: "-shop", want: "cd ./-shop && run"},
		"backslash is quoted":             {folder: `my\shop`, want: `cd './my\shop' && run`},
		"hidden folder skips CDPATH":      {folder: ".shop", want: "cd ./.shop && run"},
		"explicit relative path is kept":  {folder: "./my-shop", want: "cd ./my-shop && run"},
		"parent path is kept":             {folder: "../my-shop", want: "cd ../my-shop && run"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, inProjectFolder(tc.folder, "run"))
		})
	}
}

func TestPrintCreateSummaryOmitsMakeSetup(t *testing.T) {
	t.Run("docker interactive success screen", func(t *testing.T) {
		output, err := captureStdout(func() error {
			printCreateSummary(t.Context(), &createOptions{
				projectFolder: "demo-shop",
				useDocker:     true,
				interactive:   true,
			})
			return nil
		})
		require.NoError(t, err)

		plain := ansi.Strip(output)
		assert.Contains(t, plain, "Access your shop")
		assert.NotContains(t, plain, "make setup")
		assert.Contains(t, plain, "shopware-cli project dev")
		assert.Contains(t, plain, "http://127.0.0.1:8000")
		assert.Contains(t, plain, "http://127.0.0.1:8000/admin")
	})
}

func TestPrintCreateSummaryWorkflowGuideposts(t *testing.T) {
	for _, ci := range []string{shop.CINone, shop.CIGitHub, shop.CIGitLab} {
		for _, docker := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/docker=%t", ci, docker), func(t *testing.T) {
				output, err := captureStdout(func() error {
					printCreateSummary(t.Context(), &createOptions{
						projectFolder: ".",
						selectedCI:    ci,
						useDocker:     docker,
						interactive:   true,
					})
					return nil
				})
				require.NoError(t, err)
				plain := ansi.Strip(output)
				assert.Contains(t, plain, "shopware-cli project validate .")
				assert.Contains(t, plain, "shopware-cli extension fix custom/plugins/MyPlugin --dry-run")
				assert.Contains(t, plain, "shopware-cli project dump --output dump.sql")
				assert.Equal(t, docker, strings.Contains(plain, "http://127.0.0.1:8000"))
				assert.Equal(t, docker, strings.Contains(plain, "host PHP 8.2+"))
				assert.Equal(t, ci == shop.CIGitHub, strings.Contains(plain, ".github/workflows/ci.yml"))
				assert.Equal(t, ci == shop.CIGitLab, strings.Contains(plain, ".gitlab-ci.yml"))
				assert.NotContains(t, plain, "shopware-cli project deploy")
			})
		}
	}
}

func TestPrintCreateSummaryNonInteractiveGuideposts(t *testing.T) {
	for _, ci := range []string{shop.CINone, shop.CIGitHub, shop.CIGitLab} {
		for _, docker := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/docker=%t", ci, docker), func(t *testing.T) {
				stderr, err := os.CreateTemp(t.TempDir(), "stderr")
				require.NoError(t, err)
				defer func() { require.NoError(t, stderr.Close()) }()
				original := os.Stderr
				os.Stderr = stderr
				t.Cleanup(func() { os.Stderr = original })
				ctx := system.WithInteraction(t.Context(), false)
				opts := &createOptions{
					projectFolder:  "demo-shop",
					selectedCI:     ci,
					useDocker:      docker,
					useLocalDomain: docker,
				}
				stdout, err := captureStdout(func() error {
					printCreateSummary(ctx, opts)
					return nil
				})
				require.NoError(t, err)
				assert.Empty(t, stdout)
				output, err := os.ReadFile(stderr.Name())
				require.NoError(t, err)
				plain := string(output)
				assert.NotContains(t, plain, "\x1b")
				assert.Contains(t, plain, "shopware-cli project validate .")
				assert.Contains(t, plain, "shopware-cli extension fix custom/plugins/MyPlugin --dry-run")
				assert.Contains(t, plain, "shopware-cli project dump --output dump.sql")
				assert.Equal(t, docker, strings.Contains(plain, "host PHP 8.2+"))
				assert.Equal(t, ci == shop.CIGitHub, strings.Contains(plain, ".github/workflows/ci.yml"))
				assert.Equal(t, ci == shop.CIGitLab, strings.Contains(plain, ".gitlab-ci.yml"))
				assert.NotContains(t, plain, "Access your shop")
				assert.NotContains(t, plain, "shopware-cli project proxy setup")
				assert.False(t, system.IsInteractionEnabled(ctx))
				assert.False(t, opts.interactive)
			})
		}
	}
}
