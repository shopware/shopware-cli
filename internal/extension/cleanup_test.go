package extension

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/testhelper"
)

func TestCleanupExtensionFolder_RemovesDefaultNotAllowedPaths(t *testing.T) {
	tmpDir := t.TempDir()

	// Create some default not-allowed paths
	pathsToCreate := []string{
		".git",
		".github",
		"tests",
		"var",
		"phpstan.neon",
		"Makefile",
	}

	for _, p := range pathsToCreate {
		fullPath := filepath.Join(tmpDir, p)
		if filepath.Ext(p) == "" && !contains([]string{"phpstan.neon", "Makefile"}, p) {
			// Add a file inside directories
			testhelper.WriteFile(t, filepath.Join(fullPath, "test.txt"), "test")
		} else {
			testhelper.WriteFile(t, fullPath, "test")
		}
	}

	// Create a file that should remain
	testhelper.WriteFile(t, filepath.Join(tmpDir, "composer.json"), "{}")

	err := CleanupExtensionFolder(tmpDir, nil)
	require.NoError(t, err)

	// Verify not-allowed paths are removed
	for _, p := range pathsToCreate {
		_, err := os.Stat(filepath.Join(tmpDir, p))
		assert.True(t, os.IsNotExist(err), "Expected %s to be removed", p)
	}

	// Verify allowed file remains
	_, err = os.Stat(filepath.Join(tmpDir, "composer.json"))
	assert.NoError(t, err, "composer.json should remain")
}

func TestCleanupExtensionFolder_RemovesShopwareCliCache(t *testing.T) {
	for _, tt := range []struct {
		name            string
		additionalPaths []string
	}{
		{
			name: "default exclusions",
		},
		{
			name:            "custom exclusions",
			additionalPaths: []string{"custom-build"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			cacheDir := filepath.Join(tmpDir, ".cache", "shopware-cli")
			testhelper.WriteFile(t, filepath.Join(cacheDir, "folders", "ab", "cached-assets", "app.js"), "cached assets")

			retainedFiles := []string{
				"composer.json",
				"src/Resources/public/administration/js/app.js",
				"src/Resources/app/storefront/dist/storefront/js/app.js",
				".cache/other-tool/data.json",
			}
			for _, file := range retainedFiles {
				testhelper.WriteFile(t, filepath.Join(tmpDir, file), "keep")
			}

			require.NoError(t, CleanupExtensionFolder(tmpDir, tt.additionalPaths))

			assert.NoDirExists(t, cacheDir)
			for _, file := range retainedFiles {
				assert.FileExists(t, filepath.Join(tmpDir, file))
			}
		})
	}
}

func TestCleanupExtensionFolder_RemovesNotAllowedFilesInSubdirectories(t *testing.T) {
	tmpDir := t.TempDir()

	subDir := filepath.Join(tmpDir, "src", "Resources")

	// Create not-allowed files in subdirectories
	notAllowedFiles := []string{
		filepath.Join(tmpDir, ".DS_Store"),
		filepath.Join(subDir, ".DS_Store"),
		filepath.Join(subDir, ".gitignore"),
		filepath.Join(subDir, ".gitkeep"),
		filepath.Join(subDir, "eslint.config.js"),
	}

	for _, f := range notAllowedFiles {
		testhelper.WriteFile(t, f, "test")
	}

	// Create a file that should remain
	testhelper.WriteFile(t, filepath.Join(subDir, "index.js"), "test")

	err := CleanupExtensionFolder(tmpDir, nil)
	require.NoError(t, err)

	// Verify not-allowed files are removed
	for _, f := range notAllowedFiles {
		_, err := os.Stat(f)
		assert.True(t, os.IsNotExist(err), "Expected %s to be removed", f)
	}

	// Verify allowed file remains
	_, err = os.Stat(filepath.Join(subDir, "index.js"))
	assert.NoError(t, err, "index.js should remain")
}

func TestCleanupExtensionFolder_RemovesNotAllowedExtensions(t *testing.T) {
	tmpDir := t.TempDir()

	// Create files with not-allowed extensions
	notAllowedExtFiles := []string{
		"archive.zip",
		"backup.tar",
		"data.tar.gz",
		"tool.phar",
	}

	for _, f := range notAllowedExtFiles {
		testhelper.WriteFile(t, filepath.Join(tmpDir, f), "test")
	}

	// Create a file that should remain
	testhelper.WriteFile(t, filepath.Join(tmpDir, "main.js"), "test")

	err := CleanupExtensionFolder(tmpDir, nil)
	require.NoError(t, err)

	// Verify not-allowed extension files are removed
	for _, f := range notAllowedExtFiles {
		_, err := os.Stat(filepath.Join(tmpDir, f))
		assert.True(t, os.IsNotExist(err), "Expected %s to be removed", f)
	}

	// Verify allowed file remains
	_, err = os.Stat(filepath.Join(tmpDir, "main.js"))
	assert.NoError(t, err, "main.js should remain")
}

func TestCleanupExtensionFolder_WithAdditionalPaths(t *testing.T) {
	tmpDir := t.TempDir()

	// Create custom paths that should be removed
	customPaths := []string{
		"custom-build",
		"node_modules",
	}

	for _, p := range customPaths {
		testhelper.WriteFile(t, filepath.Join(tmpDir, p, "file.txt"), "test")
	}

	// Create a file that should remain
	testhelper.WriteFile(t, filepath.Join(tmpDir, "src.js"), "test")

	err := CleanupExtensionFolder(tmpDir, customPaths)
	require.NoError(t, err)

	// Verify custom paths are removed
	for _, p := range customPaths {
		_, err := os.Stat(filepath.Join(tmpDir, p))
		assert.True(t, os.IsNotExist(err), "Expected %s to be removed", p)
	}

	// Verify allowed file remains
	_, err = os.Stat(filepath.Join(tmpDir, "src.js"))
	assert.NoError(t, err)
}

func TestCleanupExtensionFolder_DoesNotMutateGlobalSlice(t *testing.T) {
	tmpDir := t.TempDir()

	originalLen := len(defaultNotAllowedPaths)

	// Call with additional paths
	err := CleanupExtensionFolder(tmpDir, []string{"extra1", "extra2"})
	require.NoError(t, err)

	// Verify global slice was not mutated
	assert.Equal(t, originalLen, len(defaultNotAllowedPaths), "defaultNotAllowedPaths should not be mutated")
}

func TestCleanupExtensionFolder_EmptyDirectory(t *testing.T) {
	tmpDir := t.TempDir()

	err := CleanupExtensionFolder(tmpDir, nil)
	require.NoError(t, err)
}

func TestCleanupExtensionFolder_NestedNodeModules(t *testing.T) {
	tmpDir := t.TempDir()

	// Create nested node_modules that matches default path
	nestedPath := filepath.Join(tmpDir, "src", "Resources", "app", "administration", "node_modules")
	testhelper.WriteFile(t, filepath.Join(nestedPath, "package.json"), "{}")

	err := CleanupExtensionFolder(tmpDir, nil)
	require.NoError(t, err)

	// The exact path src/Resources/app/administration/node_modules should be removed
	_, err = os.Stat(nestedPath)
	assert.True(t, os.IsNotExist(err), "node_modules should be removed")
}

func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}
