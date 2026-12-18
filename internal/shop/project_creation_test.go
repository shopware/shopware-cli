package shop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/shyim/go-composer/repository"
	"github.com/shyim/go-version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/shopware/shopware-cli/logging"
)

func TestFilterInstallVersions(t *testing.T) {
	t.Parallel()

	releases := []repository.Version{
		{Version: "6.7.12.x-dev"},
		{Version: "6.7.12.1"},
		{Version: "v6.7.11.1"},
		{Version: "dev-trunk"},
		{Version: "invalid"},
		{Version: "6.3.0.0"},
	}

	filtered := FilterInstallVersions(releases)
	got := make([]string, 0, len(filtered))
	for _, filteredVersion := range filtered {
		got = append(got, filteredVersion.String())
	}

	assert.Equal(t, []string{"6.7.12.1", "6.7.11.1"}, got)
}

func TestResolveInstallVersion(t *testing.T) {
	t.Parallel()

	versions := []*version.Version{
		version.Must(version.NewVersion("6.6.1.0-rc1")),
		version.Must(version.NewVersion("6.6.0.0")),
		version.Must(version.NewVersion("6.5.8.0")),
	}

	tests := []struct {
		name     string
		selected string
		versions []*version.Version
		want     string
		wantErr  bool
	}{
		{name: "latest stable", selected: VersionLatest, versions: versions, want: "6.6.0.0"},
		{
			name:     "latest falls back to RC",
			selected: VersionLatest,
			versions: []*version.Version{
				version.Must(version.NewVersion("6.7.0.0-rc2")),
				version.Must(version.NewVersion("6.7.0.0-rc1")),
			},
			want: "6.7.0.0-rc2",
		},
		{name: "exact version", selected: "6.5.8.0", versions: versions, want: "6.5.8.0"},
		{name: "dev branch", selected: "dev-trunk", versions: versions, want: "dev-trunk"},
		{name: "missing latest", selected: VersionLatest, wantErr: true},
		{name: "unknown version", selected: "6.4.0.0", versions: versions, wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			resolved, err := ResolveInstallVersion(test.selected, test.versions)
			if test.wantErr {
				assert.Error(t, err)
				assert.Empty(t, resolved)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.want, resolved)
		})
	}
}

func TestValidateProjectFolder(t *testing.T) {
	t.Parallel()

	t.Run("accepts a missing folder", func(t *testing.T) {
		t.Parallel()
		assert.NoError(t, ValidateProjectFolder(filepath.Join(t.TempDir(), "shop")))
	})

	t.Run("accepts an empty folder", func(t *testing.T) {
		t.Parallel()
		projectFolder := filepath.Join(t.TempDir(), "shop")
		require.NoError(t, os.Mkdir(projectFolder, 0o755))
		assert.NoError(t, ValidateProjectFolder(projectFolder))
	})

	t.Run("accepts a user-facing name with uppercase, spaces and umlauts", func(t *testing.T) {
		t.Parallel()
		projectFolder := filepath.Join(t.TempDir(), "München Shop")
		require.NoError(t, os.MkdirAll(projectFolder, 0o755))
		assert.NoError(t, ValidateProjectFolder(projectFolder))
	})

	t.Run("accepts a camelCase name", func(t *testing.T) {
		t.Parallel()
		projectFolder := filepath.Join(t.TempDir(), "myShopwareProject")
		require.NoError(t, os.MkdirAll(projectFolder, 0o755))
		assert.NoError(t, ValidateProjectFolder(projectFolder))
	})

	t.Run("rejects a non-empty folder", func(t *testing.T) {
		t.Parallel()
		projectFolder := filepath.Join(t.TempDir(), "shop")
		require.NoError(t, os.Mkdir(projectFolder, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(projectFolder, "existing"), nil, 0o600))
		assert.ErrorContains(t, ValidateProjectFolder(projectFolder), "not empty")
	})

	t.Run("rejects a file", func(t *testing.T) {
		t.Parallel()
		projectFolder := filepath.Join(t.TempDir(), "shop")
		require.NoError(t, os.WriteFile(projectFolder, nil, 0o600))
		assert.ErrorContains(t, ValidateProjectFolder(projectFolder), "not a directory")
	})
}

func TestValidateDeploymentMethod(t *testing.T) {
	t.Parallel()

	for _, deploymentMethod := range []string{
		DeploymentNone,
		DeploymentContainer,
		DeploymentDeployer,
		DeploymentPlatformSH,
		DeploymentShopwarePaaS,
	} {
		t.Run(deploymentMethod, func(t *testing.T) {
			t.Parallel()
			assert.NoError(t, ValidateDeploymentMethod(deploymentMethod))
		})
	}

	assert.Error(t, ValidateDeploymentMethod("invalid"))
}

func TestValidateCISystem(t *testing.T) {
	t.Parallel()

	for _, ciSystem := range []string{CINone, CIGitHub, CIGitLab} {
		t.Run(ciSystem, func(t *testing.T) {
			t.Parallel()
			assert.NoError(t, ValidateCISystem(ciSystem))
		})
	}

	assert.Error(t, ValidateCISystem("jenkins"))
}

func TestShopwareProjectScaffoldAgenticCommerceEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		version   string
		requested bool
		want      bool
	}{
		{version: "6.7.16.2", requested: true, want: false},
		{version: "6.7.17.0", requested: true, want: true},
		{version: "6.7.17.0", requested: false, want: false},
		{version: "6.8.0.0", requested: true, want: false},
		{version: "dev-trunk", requested: true, want: false},
	}

	for _, test := range tests {
		t.Run(fmt.Sprintf("%s/requested=%t", test.version, test.requested), func(t *testing.T) {
			t.Parallel()
			scaffold := ShopwareProjectScaffold{Version: test.version, UseAgenticCommerce: test.requested}

			assert.Equal(t, test.want, scaffold.AgenticCommerceEnabled())
		})
	}
}

func TestShopwareProjectScaffoldNormalize(t *testing.T) {
	t.Parallel()

	t.Run("applies defaults", func(t *testing.T) {
		t.Parallel()
		scaffold := ShopwareProjectScaffold{}

		scaffold.Normalize()

		assert.Equal(t, DeploymentNone, scaffold.DeploymentMethod)
		assert.Equal(t, CINone, scaffold.CISystem)
		assert.False(t, scaffold.UseElasticsearch)
	})

	t.Run("leaves the Agentic Commerce choice to AgenticCommerceEnabled", func(t *testing.T) {
		t.Parallel()
		scaffold := ShopwareProjectScaffold{Version: "6.6.10.0", UseAgenticCommerce: true}

		scaffold.Normalize()

		assert.True(t, scaffold.UseAgenticCommerce)
	})

	t.Run("enables Elasticsearch for Shopware PaaS", func(t *testing.T) {
		t.Parallel()
		scaffold := ShopwareProjectScaffold{DeploymentMethod: DeploymentShopwarePaaS}

		scaffold.Normalize()

		assert.True(t, scaffold.UseElasticsearch)
	})

	t.Run("keeps the requested PHP version for a container deployment", func(t *testing.T) {
		t.Parallel()
		scaffold := ShopwareProjectScaffold{DeploymentMethod: DeploymentContainer, PHPVersion: "8.3"}

		scaffold.Normalize()

		assert.Equal(t, "8.3", scaffold.PHPVersion)
	})

	t.Run("falls back to the highest supported PHP version", func(t *testing.T) {
		t.Parallel()
		scaffold := ShopwareProjectScaffold{DeploymentMethod: DeploymentContainer}

		scaffold.Normalize()

		assert.Equal(t, SupportedPHPVersions[len(SupportedPHPVersions)-1], scaffold.PHPVersion)
	})

	t.Run("does not pin a PHP version without a container deployment", func(t *testing.T) {
		t.Parallel()
		scaffold := ShopwareProjectScaffold{DeploymentMethod: DeploymentNone}

		scaffold.Normalize()

		assert.Empty(t, scaffold.PHPVersion)
	})
}

func TestShopwareProjectScaffoldValidate(t *testing.T) {
	t.Parallel()

	validScaffold := func(t *testing.T) ShopwareProjectScaffold {
		t.Helper()
		return ShopwareProjectScaffold{
			ProjectFolder:    filepath.Join(t.TempDir(), "shop"),
			Version:          "6.6.10.0",
			DeploymentMethod: DeploymentNone,
			CISystem:         CINone,
		}
	}

	t.Run("accepts valid options", func(t *testing.T) {
		t.Parallel()
		scaffold := validScaffold(t)
		assert.NoError(t, scaffold.Validate())
	})

	t.Run("rejects an empty version", func(t *testing.T) {
		t.Parallel()
		scaffold := validScaffold(t)
		scaffold.Version = ""
		assert.ErrorContains(t, scaffold.Validate(), "version must not be empty")
	})

	t.Run("rejects an invalid deployment", func(t *testing.T) {
		t.Parallel()
		scaffold := validScaffold(t)
		scaffold.DeploymentMethod = "invalid"
		assert.ErrorContains(t, scaffold.Validate(), "invalid deployment method")
	})

	t.Run("rejects an invalid CI system", func(t *testing.T) {
		t.Parallel()
		scaffold := validScaffold(t)
		scaffold.CISystem = "jenkins"
		assert.ErrorContains(t, scaffold.Validate(), "invalid CI system")
	})
}

func TestProjectFolderRollback(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		existing bool
	}{
		{name: "new folder"},
		{name: "existing folder", existing: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, "clients", "acme", "shop")
			if test.existing {
				require.NoError(t, os.MkdirAll(path, 0o755))
			}
			folder, err := NewProjectFolder(path)
			require.NoError(t, err)
			require.NoError(t, folder.Prepare())
			require.NoError(t, os.MkdirAll(filepath.Join(path, "vendor"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(path, "composer.json"), nil, 0o600))
			assert.ErrorIs(t, folder.Rollback(t.Context(), context.Canceled), context.Canceled)
			if test.existing {
				entries, err := os.ReadDir(path)
				require.NoError(t, err)
				assert.Empty(t, entries)
			} else {
				assert.NoDirExists(t, filepath.Join(root, "clients"))
			}
			assert.DirExists(t, root)
		})
	}
}

func TestProjectFolderRejectsInvalidPaths(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"", "/"} {
		_, err := NewProjectFolder(path)
		assert.Error(t, err)
	}
	var zero ProjectFolder
	assert.Error(t, zero.Prepare())
}

func TestProjectFolderPreservesFilesBeforePreparation(t *testing.T) {
	t.Parallel()
	path := t.TempDir()
	folder, err := NewProjectFolder(path)
	require.NoError(t, err)
	file := filepath.Join(path, "existing")
	require.NoError(t, os.WriteFile(file, []byte("keep"), 0o600))
	err = folder.Prepare()
	require.Error(t, err)
	assert.ErrorIs(t, folder.Rollback(t.Context(), err), err)
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "keep", string(content))
}

func TestProjectFolderPreservesNewSiblingInCreatedParent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	folder, err := NewProjectFolder(filepath.Join(root, "parent", "shop"))
	require.NoError(t, err)
	require.NoError(t, folder.Prepare())
	sibling := filepath.Join(root, "parent", "unrelated")
	require.NoError(t, os.WriteFile(sibling, nil, 0o600))
	err = folder.Rollback(t.Context(), context.Canceled)
	assert.ErrorIs(t, err, context.Canceled)
	assert.FileExists(t, sibling)
	assert.NoDirExists(t, filepath.Join(root, "parent", "shop"))
}

func TestProjectFolderDoesNotLogCleanupBeforeWriting(t *testing.T) {
	t.Parallel()
	core, logs := observer.New(zap.InfoLevel)
	ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())
	folder, err := NewProjectFolder(filepath.Join(t.TempDir(), "missing", "shop"))
	require.NoError(t, err)
	assert.ErrorIs(t, folder.Rollback(ctx, context.Canceled), context.Canceled)
	assert.Zero(t, logs.Len())
}

func TestProjectFolderPreparationFailsWithoutLoggingCleanup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0o555))
	t.Cleanup(func() { require.NoError(t, os.Chmod(root, 0o755)) })
	core, logs := observer.New(zap.InfoLevel)
	ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())
	path := filepath.Join(root, "shop")
	folder, err := NewProjectFolder(path)
	require.NoError(t, err)
	err = folder.Prepare()
	if err == nil {
		t.Skip("requires a user without permission to write to read-only directories")
	}
	assert.ErrorIs(t, err, os.ErrPermission)
	assert.ErrorIs(t, folder.Rollback(ctx, err), err)
	assert.Zero(t, logs.Len())
	assert.NoDirExists(t, path)
	assert.DirExists(t, root)
}

func TestProjectFolderRejectsRootSymlink(t *testing.T) {
	t.Parallel()
	link := filepath.Join(t.TempDir(), "root")
	require.NoError(t, os.Symlink("/", link))
	_, err := NewProjectFolder(link)
	assert.Error(t, err)
}
