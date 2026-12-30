package upgrade

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/testhelper"
)

func writeLocks(t *testing.T) (currentPath, resolvedPath string) {
	t.Helper()
	dir := t.TempDir()
	currentPath = filepath.Join(dir, "composer.lock")
	resolvedPath = filepath.Join(dir, "resolved.lock")

	testhelper.WriteFile(t, currentPath, testhelper.ComposerLock(
		testhelper.LockPackage{
			Name:    "shopware/core",
			Version: "v6.6.10.3",
		},
		testhelper.LockPackage{
			Name:    "swag/demo",
			Version: "2.0.0",
			Type:    "shopware-platform-plugin",
		},
		testhelper.LockPackage{
			Name:    "acme/other",
			Version: "2.0.0",
		},
		testhelper.LockPackage{
			Name:    "legacy/package",
			Version: "1.0.0",
		},
		testhelper.LockPackage{
			Name:    "vendor/untouched",
			Version: "1.0.0",
		},
	))
	testhelper.WriteFile(t, resolvedPath, testhelper.ComposerLock(
		testhelper.LockPackage{
			Name:    "shopware/core",
			Version: "v6.7.11.0",
		},
		testhelper.LockPackage{
			Name:    "shopware/deployment-helper",
			Version: "v0.5.1",
		},
		testhelper.LockPackage{
			Name:    "swag/demo",
			Version: "2.1.3",
			Type:    "shopware-platform-plugin",
		},
		testhelper.LockPackage{
			Name:    "acme/other",
			Version: "1.9.0",
		},
		testhelper.LockPackage{
			Name:    "vendor/untouched",
			Version: "1.0.0",
		},
	))
	return currentPath, resolvedPath
}

func TestDiffLocks(t *testing.T) {
	currentPath, resolvedPath := writeLocks(t)

	changes := diffLocks(currentPath, resolvedPath)
	require.Len(t, changes, 5)

	assert.Equal(t, []PackageChange{
		{
			Name: "acme/other",
			From: "2.0.0",
			To:   "1.9.0",
			Op:   "downgrade",
		},
		{
			Name: "legacy/package",
			From: "1.0.0",
			Op:   "remove",
		},
		{
			Name: "shopware/core",
			From: "6.6.10.3",
			To:   "6.7.11.0",
			Op:   "upgrade",
		},
		{
			Name: "shopware/deployment-helper",
			To:   "0.5.1",
			Op:   "install",
		},
		{
			Name: "swag/demo",
			From: "2.0.0",
			To:   "2.1.3",
			Op:   "upgrade",
		},
	}, changes)
}

func TestDiffLocksMissingResolvedLock(t *testing.T) {
	currentPath, _ := writeLocks(t)
	assert.Nil(t, diffLocks(currentPath, filepath.Join(t.TempDir(), "missing.lock")))
}

func resolvedTestResult(t *testing.T) ResolveResult {
	t.Helper()
	currentPath, resolvedPath := writeLocks(t)
	return ResolveResult{
		OK:      true,
		Changes: diffLocks(currentPath, resolvedPath),
	}
}

func TestResolvedVersion(t *testing.T) {
	result := resolvedTestResult(t)

	assert.Equal(t, "2.1.3", result.ResolvedVersion("swag/demo"))
	assert.Equal(t, "2.1.3", result.ResolvedVersion("Swag/Demo"), "Composer package names are case-insensitive")
	assert.Equal(t, "6.7.11.0", result.ResolvedVersion("shopware/core"))
	assert.Empty(t, result.ResolvedVersion("vendor/untouched"))
}

func TestLockVersionsIncludesDevelopmentPackages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "composer.lock")
	testhelper.WriteFile(t, path, `{
		"packages": [{"name": "shopware/core", "version": "v6.7.11.0"}],
		"packages-dev": [{"name": "phpunit/phpunit", "version": "v11.5.0"}]
	}`)

	assert.Equal(t, map[string]string{
		"shopware/core":   "6.7.11.0",
		"phpunit/phpunit": "11.5.0",
	}, lockVersions(path))
}

func TestApplyResolvedVersions(t *testing.T) {
	results := []ExtensionResult{
		{
			Extension: InstalledExtension{
				Name:    "SwagDemo",
				Package: "swag/demo",
				Version: "2.0.0",
			},
			Status:    ExtNeedsUpdate,
			Available: "2.1.0",
		},
		{
			Extension: InstalledExtension{
				Name:    "Untouched",
				Package: "vendor/untouched",
				Version: "1.0.0",
			},
			Status:    ExtOK,
			Available: "1.0.0",
		},
		{
			Extension: InstalledExtension{
				Name:    "LocalPlugin",
				Version: "1.0.0",
			},
			Status: ExtReview,
		},
	}

	ApplyResolvedVersions(results, resolvedTestResult(t))

	// Re-sorted by severity: NeedsUpdate, Review, OK.
	assert.Equal(t, "SwagDemo", results[0].Extension.Name)
	assert.Equal(t, "2.1.3", results[0].Available, "metadata guess is replaced by the resolved release")
	assert.Equal(t, "LocalPlugin", results[1].Extension.Name)
	assert.Empty(t, results[1].Available, "local extensions stay untouched")
	assert.Equal(t, "Untouched", results[2].Extension.Name)
	assert.Equal(t, "1.0.0", results[2].Available, "unchanged packages keep their version")
}

func TestResolveResultSecurityBlocked(t *testing.T) {
	blocked := ResolveResult{
		OK:     false,
		Report: `- shopware/core v6.7.12.1 requires dompdf/dompdf 3.1.4 -> found dompdf/dompdf[v3.1.4] but these were not loaded, because they are affected by security advisories ("PKSA-cv56-2228-pzqx")`,
	}
	assert.True(t, blocked.SecurityBlocked())

	conflict := ResolveResult{
		OK:     false,
		Report: "requires shopware/core v6.7.6.0 but it conflicts with your root composer.json require",
	}
	assert.False(t, conflict.SecurityBlocked())

	ok := ResolveResult{
		OK:     true,
		Report: "affected by security advisories",
	}
	assert.False(t, ok.SecurityBlocked(), "a successful resolution is never security-blocked")
}

func TestApplyResolvedVersionsOverridesMetadataBlockers(t *testing.T) {
	resolve := resolvedTestResult(t)
	require.True(t, resolve.OK)

	results := []ExtensionResult{
		// Not in the lock diff: the solver kept the installed release.
		{
			Extension: InstalledExtension{
				Name:    "FroshTools",
				Package: "frosh/tools",
				Version: "3.12.0",
			},
			Status: ExtBlocked,
		},
		// In the diff: the solver picked a newer release.
		{
			Extension: InstalledExtension{
				Name:    "SwagDemo",
				Package: "swag/demo",
				Version: "2.0.0",
			},
			Status: ExtMismatch,
		},
	}
	ApplyResolvedVersions(results, resolve)

	// Re-sorted by severity: NeedsUpdate (SwagDemo) before OK (FroshTools).
	assert.Equal(t, "SwagDemo", results[0].Extension.Name)
	assert.Equal(t, ExtNeedsUpdate, results[0].Status)
	assert.Equal(t, "2.1.3", results[0].Available)
	assert.Equal(t, "Composer resolution determined the final compatibility result.", results[0].Detail)

	assert.Equal(t, "FroshTools", results[1].Extension.Name)
	assert.Equal(t, ExtOK, results[1].Status, "a successful resolve disproves the metadata blocker")
	assert.Equal(t, "3.12.0", results[1].Available)
	assert.Contains(t, results[1].Detail, "installed release")
	assert.Contains(t, results[1].Detail, "Composer resolution determined the final compatibility result")
	assert.NotContains(t, results[1].Detail, "wrong or incomplete")
}

func TestApplyResolvedVersionsReconcilesDowngradeUpgradeAndRemovals(t *testing.T) {
	results := []ExtensionResult{
		{
			Extension: InstalledExtension{
				Name:    "RedMagnalisterSW6",
				Package: "store.shopware.com/redmagnalistersw6",
				Version: "3.3.139",
			},
			Status:    ExtOK,
			Available: "3.3.139",
		},
		{
			Extension: InstalledExtension{
				Name:    "TcinnAdvancedCheckoutPlugin",
				Package: "store.shopware.com/tcinnadvancedcheckoutplugin",
				Version: "2.5.1",
			},
			Status:    ExtOK,
			Available: "2.5.1",
		},
		{
			Extension: InstalledExtension{
				Name:    "KeptDespiteGuess",
				Package: "swag/kept",
				Version: "1.0.0",
			},
			Status:    ExtNeedsUpdate,
			Available: "1.1.0",
		},
		{
			Extension: InstalledExtension{
				Name:    "RemovedPreviouslyOK",
				Package: "swag/removed",
				Version: "1.0.0",
			},
			Status:    ExtOK,
			Available: "1.0.0",
		},
		{
			Extension: InstalledExtension{
				Name:    "DeprecatedUpgraded",
				Package: "swag/deprecated",
				Version: "1.0.0",
			},
			Status:    ExtDeprecated,
			Available: "1.0.0",
		},
	}

	resolve := ResolveResult{
		OK: true,
		Changes: []PackageChange{
			{
				Name: "store.shopware.com/redmagnalistersw6",
				From: "3.3.139",
				To:   "3.3.100",
				Op:   "downgrade",
			},
			{
				Name: "store.shopware.com/tcinnadvancedcheckoutplugin",
				From: "2.5.1",
				To:   "2.6.0",
				Op:   "upgrade",
			},
			{
				Name: "swag/removed",
				From: "1.0.0",
				Op:   "remove",
			},
			{
				Name: "swag/deprecated",
				From: "1.0.0",
				To:   "1.1.0",
				Op:   "upgrade",
			},
		},
	}

	ApplyResolvedVersions(results, resolve)

	// Severity order: Blocked (removed), Downgrade, Deprecated, NeedsUpdate, OK.
	require.Len(t, results, 5)

	assert.Equal(t, "RemovedPreviouslyOK", results[0].Extension.Name)
	assert.Equal(t, ExtBlocked, results[0].Status)
	assert.Empty(t, results[0].Available)
	assert.Contains(t, results[0].Detail, "removes this package")

	assert.Equal(t, "RedMagnalisterSW6", results[1].Extension.Name)
	assert.Equal(t, ExtDowngrade, results[1].Status)
	assert.True(t, results[1].Status.BlocksUpgrade())
	assert.Equal(t, "3.3.100", results[1].Available)
	assert.Contains(t, results[1].Detail, "downgrading from 3.3.139 to 3.3.100")

	assert.Equal(t, "DeprecatedUpgraded", results[2].Extension.Name)
	assert.Equal(t, ExtDeprecated, results[2].Status, "deprecation warning must survive an upgrade")
	assert.Equal(t, "1.1.0", results[2].Available)

	assert.Equal(t, "TcinnAdvancedCheckoutPlugin", results[3].Extension.Name)
	assert.Equal(t, ExtNeedsUpdate, results[3].Status, "previously ok extension upgraded by composer must become needs update")
	assert.Equal(t, "2.6.0", results[3].Available)

	assert.Equal(t, "KeptDespiteGuess", results[4].Extension.Name)
	assert.Equal(t, ExtOK, results[4].Status, "unchanged package must not stay needs update")
	assert.Equal(t, "1.0.0", results[4].Available)
}

func TestApplyResolvedVersionsRemovedPackageStaysBlocked(t *testing.T) {
	// A transitively installed extension can be dropped by the solver; that
	// must not read as "kept at the installed release".
	results := []ExtensionResult{
		{
			Extension: InstalledExtension{
				Name:    "SwagGone",
				Package: "swag/gone",
				Version: "1.0.0",
			},
			Status:    ExtBlocked,
			Available: "x",
		},
	}
	ApplyResolvedVersions(results, ResolveResult{
		OK: true,
		Changes: []PackageChange{
			{
				Name: "swag/gone",
				From: "1.0.0",
				Op:   "remove",
			},
		},
	})

	assert.Equal(t, ExtBlocked, results[0].Status, "a removal is not compatibility")
	assert.Empty(t, results[0].Available)
	assert.Contains(t, results[0].Detail, "removes this package")
}

func TestApplyResolvedVersionsKeepsBlockersOnFailedResolve(t *testing.T) {
	results := []ExtensionResult{
		{
			Extension: InstalledExtension{
				Name:    "SwagBlocked",
				Package: "swag/blocked",
				Version: "3.2.0",
			},
			Status: ExtBlocked,
			Detail: "original",
		},
	}
	ApplyResolvedVersions(results, ResolveResult{
		OK: false,
	})

	assert.Equal(t, ExtBlocked, results[0].Status, "a failed resolve proves nothing")
	assert.Equal(t, "original", results[0].Detail)
}
