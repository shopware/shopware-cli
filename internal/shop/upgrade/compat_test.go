package upgrade

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/shyim/go-composer"
	"github.com/shyim/go-composer/repository"
	"github.com/shyim/go-version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	account_api "github.com/shopware/shopware-cli/internal/account-api"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

type fakeProvider map[string]*repository.Package

func (f fakeProvider) Package(_ context.Context, name string) (*repository.Package, error) {
	if p, ok := f[name]; ok {
		return p, nil
	}
	return nil, repository.ErrPackageNotFound
}

func release(name, ver, coreConstraint string) repository.Version {
	rel := repository.Version{
		Name:    name,
		Version: ver,
	}
	if coreConstraint != "" {
		rel.Require = map[string]string{"shopware/core": coreConstraint}
	}
	return rel
}

// compatUpgrader builds an upgrader whose package lookups hit an in-memory
// Composer repository and whose Store update check returns fixed results.
func compatUpgrader(t *testing.T, dir string, provider fakeProvider, store []account_api.UpdateCheckExtensionCompatibility, storeErr error) *ProjectUpgrader {
	t.Helper()
	server := httptest.NewServer(repository.NewHandler(provider))
	t.Cleanup(server.Close)

	u := NewProjectUpgrader(dir, nil)
	u.repositories = func(*composer.Json, *composer.Auth) *repository.Set {
		return repository.NewSet(repository.New(server.URL, nil))
	}
	u.extensionUpdates = func(context.Context, string, string, []account_api.UpdateCheckExtension) ([]account_api.UpdateCheckExtensionCompatibility, error) {
		return store, storeErr
	}
	u.storePlugins = func(context.Context, string, string, []string) ([]account_api.StorePlugin, error) {
		return nil, nil
	}
	return u
}

func storeStatus(name, statusType, label string) account_api.UpdateCheckExtensionCompatibility {
	return account_api.UpdateCheckExtensionCompatibility{
		Name: name,
		Status: account_api.UpdateCheckExtensionCompatibilityStatus{
			Name:  label,
			Label: label,
			Type:  statusType,
		},
	}
}

func compatVersions(t *testing.T) (*version.Version, *version.Version) {
	t.Helper()
	return version.Must(version.NewVersion("6.6.10.3")), version.Must(version.NewVersion("6.7.11.0"))
}

func TestCheckExtensionsClassification(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	u := compatUpgrader(t, dir, fakeProvider{
		"swag/ok": {
			Name: "swag/ok",
			Versions: []repository.Version{
				release("swag/ok", "2.0.0", "~6.6.0 || ~6.7.0"),
			},
		},
		"swag/needs-update": {
			Name: "swag/needs-update",
			Versions: []repository.Version{
				release("swag/needs-update", "9.1.0", "~6.7.0"),
				release("swag/needs-update", "9.0.0", "~6.7.0"),
				release("swag/needs-update", "8.3.1", "~6.6.0"),
			},
		},
		"swag/blocked": {
			Name: "swag/blocked",
			Versions: []repository.Version{
				release("swag/blocked", "3.2.0", "~6.6.0"),
			},
		},
	}, []account_api.UpdateCheckExtensionCompatibility{
		storeStatus("SwagOk", "success", "Compatible"),
		storeStatus("SwagNeedsUpdate", "warning", "Update required"),
		storeStatus("SwagBlocked", "error", "Not compatible"),
	}, nil)

	extensions := []InstalledExtension{
		{
			Name:            "SwagOk",
			Package:         "swag/ok",
			Version:         "v2.0.0",
			ComposerManaged: true,
		},
		{
			Name:            "SwagNeedsUpdate",
			Package:         "swag/needs-update",
			Version:         "8.3.1",
			ComposerManaged: true,
		},
		{
			Name:            "SwagBlocked",
			Package:         "swag/blocked",
			Version:         "3.2.0",
			ComposerManaged: true,
		},
		{
			Name:            "LocalPlugin",
			Package:         "acme/local-plugin",
			Version:         "1.0.0",
			ComposerManaged: false,
		},
	}

	results := u.CheckExtensions(t.Context(), current, target, extensions)
	require.Len(t, results, 4)

	byName := make(map[string]ExtensionResult)
	order := make([]string, 0, len(results))
	for _, r := range results {
		byName[r.Extension.Name] = r
		order = append(order, r.Extension.Name)
	}

	assert.Equal(t, ExtOK, byName["SwagOk"].Status)
	assert.Equal(t, ExtNeedsUpdate, byName["SwagNeedsUpdate"].Status)
	assert.Equal(t, "9.0.0", byName["SwagNeedsUpdate"].Available, "lowest compatible release wins")
	assert.Equal(t, ExtBlocked, byName["SwagBlocked"].Status)
	assert.Equal(t, ExtReview, byName["LocalPlugin"].Status)

	assert.Equal(t, []string{"SwagBlocked", "SwagNeedsUpdate", "LocalPlugin", "SwagOk"}, order, "most severe first")
}

func TestCheckExtensionsStoreMismatch(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	// The Store claims compatibility although no Composer release allows 6.7.
	u := compatUpgrader(t, dir, fakeProvider{
		"vendor/example": {
			Name: "vendor/example",
			Versions: []repository.Version{
				release("vendor/example", "1.0.0", "~6.6.0"),
			},
		},
	}, []account_api.UpdateCheckExtensionCompatibility{
		storeStatus("ExampleExtension", "success", "Compatible"),
	}, nil)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "ExampleExtension",
			Package:         "vendor/example",
			Version:         "1.0.0",
			ComposerManaged: true,
		},
	})

	require.Len(t, results, 1)
	assert.Equal(t, ExtMismatch, results[0].Status)
	assert.True(t, results[0].Status.BlocksUpgrade())
	assert.Contains(t, results[0].Detail, "Composer")
}

func TestCheckExtensionsDeprecated(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	u := compatUpgrader(t, dir, fakeProvider{
		"vendor/old": {
			Name: "vendor/old",
			Versions: []repository.Version{
				release("vendor/old", "2.4.1", "~6.6.0"),
			},
		},
	}, []account_api.UpdateCheckExtensionCompatibility{
		storeStatus("OldSearchAdapter", "error", "Deprecated"),
	}, nil)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "OldSearchAdapter",
			Package:         "vendor/old",
			Version:         "2.4.1",
			ComposerManaged: true,
		},
	})

	require.Len(t, results, 1)
	assert.Equal(t, ExtDeprecated, results[0].Status)
}

func TestCheckExtensionsPackageUnknownAndStoreDown(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	u := compatUpgrader(t, dir, fakeProvider{}, nil, assert.AnError)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "GhostExtension",
			Package:         "vendor/ghost",
			Version:         "1.0.0",
			ComposerManaged: true,
		},
	})

	require.Len(t, results, 1)
	assert.Equal(t, ExtReview, results[0].Status, "missing remote metadata without a local constraint is unknown, not blocked")
	assert.Contains(t, results[0].Detail, "does not declare Shopware compatibility")
	assert.Equal(t, "Not available in Store", results[0].StoreLabel)
}

func TestCheckExtensionsPrereleaseOnlyDoesNotCount(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	u := compatUpgrader(t, dir, fakeProvider{
		"vendor/rc-only": {
			Name: "vendor/rc-only",
			Versions: []repository.Version{
				release("vendor/rc-only", "2.0.0-rc1", "~6.7.0"),
				release("vendor/rc-only", "1.0.0", "~6.6.0"),
			},
		},
	}, nil, nil)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "RcOnly",
			Package:         "vendor/rc-only",
			Version:         "1.0.0",
			ComposerManaged: true,
		},
	})

	require.Len(t, results, 1)
	assert.Equal(t, ExtBlocked, results[0].Status, "prerelease compatibility does not unblock")
}

func TestTargetPHPRequirement(t *testing.T) {
	dir := setupProject(t)
	_, target := compatVersions(t)

	u := compatUpgrader(t, dir, fakeProvider{
		"shopware/core": {
			Name: "shopware/core",
			Versions: []repository.Version{
				{
					Name:    "shopware/core",
					Version: "6.7.11.0",
					Require: map[string]string{"php": ">=8.2"},
				},
			},
		},
	}, nil, nil)

	assert.Equal(t, ">=8.2", u.TargetPHPRequirement(t.Context(), target))
	assert.Empty(t, u.TargetPHPRequirement(t.Context(), version.Must(version.NewVersion("6.9.0.0"))))
}

func TestCheckExtensionsPrefersStoreListingOverPackagist(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	u := compatUpgrader(t, dir, fakeProvider{
		"swag/demo": {
			Name: "swag/demo",
			Versions: []repository.Version{
				release("swag/demo", "2.0.0", "~6.6.0 || ~6.7.0"),
			},
		},
		"vendor/private": {
			Name: "vendor/private",
			Versions: []repository.Version{
				release("vendor/private", "1.0.0", "~6.6.0 || ~6.7.0"),
			},
		},
	}, nil, nil)
	u.storePlugins = func(_ context.Context, locale, shopwareVersion string, names []string) ([]account_api.StorePlugin, error) {
		assert.Equal(t, "en_GB", locale)
		assert.Equal(t, "6.7.11.0", shopwareVersion)
		assert.ElementsMatch(t, []string{"SwagDemo", "PrivateExt"}, names)
		return []account_api.StorePlugin{{
			Name:      "SwagDemo",
			StoreLink: "https://store.shopware.com/swag-demo.html",
		}}, nil
	}

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "SwagDemo",
			Package:         "swag/demo",
			Version:         "2.0.0",
			ComposerManaged: true,
		},
		{
			Name:            "PrivateExt",
			Package:         "vendor/private",
			Version:         "1.0.0",
			ComposerManaged: true,
		},
	})
	require.Len(t, results, 2)

	byName := make(map[string]ExtensionResult)
	for _, r := range results {
		byName[r.Extension.Name] = r
	}

	assert.Equal(t, "https://store.shopware.com/swag-demo.html", byName["SwagDemo"].ChangelogURL)
	assert.Empty(t, byName["PrivateExt"].ChangelogURL, "extensions unknown to the Store keep the repository fallback")
}

func TestClassifyExtensionWithoutConstraintMetadataIsReviewNotBlocked(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	// Some repositories (e.g. the Store packagist) strip require metadata
	// entirely — that must read as "unknown", not "incompatible".
	u := compatUpgrader(t, dir, fakeProvider{
		"frosh/tools": {
			Name: "frosh/tools",
			Versions: []repository.Version{
				release("frosh/tools", "3.12.0", ""),
				release("frosh/tools", "3.11.0", ""),
			},
		},
		"swag/blocked": {
			Name: "swag/blocked",
			Versions: []repository.Version{
				release("swag/blocked", "3.2.0", "~6.6.0"),
			},
		},
	}, nil, nil)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "FroshTools",
			Package:         "frosh/tools",
			Version:         "3.12.0",
			ComposerManaged: true,
		},
		{
			Name:            "SwagBlocked",
			Package:         "swag/blocked",
			Version:         "3.2.0",
			ComposerManaged: true,
		},
	})
	require.Len(t, results, 2)

	byName := make(map[string]ExtensionResult)
	for _, r := range results {
		byName[r.Extension.Name] = r
	}

	unknown := byName["FroshTools"]
	assert.Equal(t, ExtReview, unknown.Status, "missing constraints must not block")
	assert.Contains(t, unknown.Detail, "does not declare Shopware compatibility")

	blocked := byName["SwagBlocked"]
	assert.Equal(t, ExtBlocked, blocked.Status, "known constraints excluding the target still block")
}

func TestClassifyPathInstalledPluginUsesLocalConstraint(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	u := compatUpgrader(t, dir, fakeProvider{}, nil, nil)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "MyCustomPlugin",
			Package:         "acme/custom-plugin",
			Version:         "1.0.0",
			ComposerManaged: true,
			PathInstalled:   true,
			Require:         map[string]string{"shopware/core": "~6.7.0"},
		},
		{
			Name:            "OldCustomPlugin",
			Package:         "acme/old-plugin",
			Version:         "1.0.0",
			ComposerManaged: true,
			PathInstalled:   true,
			Require:         map[string]string{"shopware/core": "~6.6.0"},
		},
	})
	require.Len(t, results, 2)

	byName := make(map[string]ExtensionResult)
	for _, r := range results {
		byName[r.Extension.Name] = r
	}

	ok := byName["MyCustomPlugin"]
	assert.Equal(t, ExtOK, ok.Status)
	assert.Equal(t, "1.0.0", ok.Available)
	assert.False(t, ok.Status.BlocksUpgrade())
	assert.Contains(t, ok.Detail, "already supports")

	blocked := byName["OldCustomPlugin"]
	assert.Equal(t, ExtBlocked, blocked.Status)
	assert.Empty(t, blocked.Available)
	assert.True(t, blocked.Status.BlocksUpgrade())
	assert.Contains(t, blocked.Detail, "shopware/core")
	assert.Contains(t, blocked.Detail, "~6.6.0")
}

func TestClassifyExtensionIgnoresOlderCompatibleReleases(t *testing.T) {
	dir := setupProject(t)
	current := version.Must(version.NewVersion("6.7.16.0"))
	target := version.Must(version.NewVersion("6.7.17.0"))

	// Installed 3.3.139 explicitly blocks 6.7.17.0, while older 3.3.100 had
	// a looser 6.7.* constraint. An older release must never be reported as
	// an available upgrade.
	u := compatUpgrader(t, dir, fakeProvider{
		"store.shopware.com/redmagnalistersw6": {
			Name: "store.shopware.com/redmagnalistersw6",
			Versions: []repository.Version{
				release("store.shopware.com/redmagnalistersw6", "3.3.139", ">=6.7.0.0 <6.7.17.0"),
				release("store.shopware.com/redmagnalistersw6", "3.3.100", "6.7.*"),
			},
		},
	}, nil, nil)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "RedMagnalisterSW6",
			Package:         "store.shopware.com/redmagnalistersw6",
			Version:         "3.3.139",
			ComposerManaged: true,
		},
	})
	require.Len(t, results, 1)
	assert.Equal(t, ExtBlocked, results[0].Status, "only older release matches — must not classify as needs update")
	assert.Empty(t, results[0].Available)
	assert.Contains(t, results[0].Detail, "3.3.100")
	assert.Contains(t, results[0].Detail, "downgrade")
}

func TestClassifyExtensionPicksLowestUpgradeNotOlderCompatibleRelease(t *testing.T) {
	dir := setupProject(t)
	current, target := compatVersions(t)

	u := compatUpgrader(t, dir, fakeProvider{
		"swag/ext": {
			Name: "swag/ext",
			Versions: []repository.Version{
				release("swag/ext", "2.2.0", "~6.7.0"),
				release("swag/ext", "2.1.0", "~6.7.0"),
				release("swag/ext", "2.0.0", "~6.6.0"),
				release("swag/ext", "1.0.0", "6.7.*"),
			},
		},
	}, nil, nil)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "SwagExt",
			Package:         "swag/ext",
			Version:         "2.0.0",
			ComposerManaged: true,
		},
	})
	require.Len(t, results, 1)
	assert.Equal(t, ExtNeedsUpdate, results[0].Status)
	assert.Equal(t, "2.1.0", results[0].Available, "must pick the lowest release greater than installed, not an older release")
}

func TestClassifyUnpublishedPackageFallsBackToLocalComposerJSON(t *testing.T) {
	dir := setupProject(t)
	pluginDir := filepath.Join(dir, "custom", "static-plugins", "MyCustomPlugin")
	pathPlugin := testhelper.PluginComposer("acme/custom-plugin", "1.0.0", `Acme\MyCustomPlugin\MyCustomPlugin`)
	pathPlugin.Require = map[string]string{"shopware/core": "~6.6.0 || ~6.7.0"}
	testhelper.WriteFile(t, filepath.Join(pluginDir, "composer.json"), pathPlugin.String())

	current, target := compatVersions(t)
	u := compatUpgrader(t, dir, fakeProvider{}, nil, nil)

	results := u.CheckExtensions(t.Context(), current, target, []InstalledExtension{
		{
			Name:            "MyCustomPlugin",
			Package:         "acme/custom-plugin",
			Path:            pluginDir,
			Version:         "1.0.0",
			ComposerManaged: true,
		},
	})
	require.Len(t, results, 1)
	assert.Equal(t, ExtOK, results[0].Status, "local composer.json is used when the package is not on Packagist")
	assert.Equal(t, "1.0.0", results[0].Available)
}
