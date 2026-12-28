package extension

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetContentHash_AdditionalCaches(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a source file
	srcDir := filepath.Join(tmpDir, "Resources", "app", "custom", "src")
	require.NoError(t, os.MkdirAll(srcDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "index.js"), []byte("console.log('v1')"), 0o644))

	entry := &ExtensionAssetConfigEntry{
		BasePath: tmpDir + "/",
		AdditionalCaches: []ConfigBuildZipAssetsAdditionalCache{
			{
				Path:        "Resources/public/custom",
				SourcePaths: []string{"Resources/app/custom/src"},
			},
		},
	}

	hash1, err := entry.GetContentHash()
	require.NoError(t, err)
	assert.NotEmpty(t, hash1)

	// Mutate the source file and verify hash changes
	entry.sumOfFiles = "" // reset cached hash
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "index.js"), []byte("console.log('v2')"), 0o644))

	hash2, err := entry.GetContentHash()
	require.NoError(t, err)
	assert.NotEqual(t, hash1, hash2)
}

func TestGetContentHash_StableAcrossBasePaths(t *testing.T) {
	// `extension package` copies the extension into a fresh temp dir on every run,
	// so the content hash must not depend on the absolute BasePath, otherwise
	// the cache key changes every run and never hits.
	build := func(t *testing.T) string {
		t.Helper()
		base := t.TempDir() + "/"

		srcDir := filepath.Join(base, "Resources", "app", "custom", "src")
		require.NoError(t, os.MkdirAll(srcDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(srcDir, "index.js"), []byte("console.log('v1')"), 0o644))

		entry := &ExtensionAssetConfigEntry{
			BasePath: base,
			AdditionalCaches: []ConfigBuildZipAssetsAdditionalCache{
				{
					Path:        "Resources/public/custom",
					SourcePaths: []string{"Resources/app/custom/src"},
				},
			},
		}

		hash, err := entry.GetContentHash()
		require.NoError(t, err)
		return hash
	}

	assert.Equal(t, build(t), build(t), "identical content in different base paths must hash equally")
}

func TestGetContentHash_AssetConfigChangeInvalidatesHash(t *testing.T) {
	tmpDir := t.TempDir()

	adminDir := filepath.Join(tmpDir, "Resources", "app", "administration", "src")
	require.NoError(t, os.MkdirAll(adminDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(adminDir, "main.js"), []byte("hello"), 0o644))

	entryFile := "Resources/app/administration/src/main.js"

	base := func() *ExtensionAssetConfigEntry {
		return &ExtensionAssetConfigEntry{
			BasePath: tmpDir + "/",
			Administration: ExtensionAssetConfigAdmin{
				Path:          "Resources/app/administration/src",
				EntryFilePath: &entryFile,
			},
		}
	}

	hash1, err := base().GetContentHash()
	require.NoError(t, err)

	// Toggling EnableESBuildForAdmin should change the hash
	e := base()
	e.EnableESBuildForAdmin = true
	hash2, err := e.GetContentHash()
	require.NoError(t, err)
	assert.NotEqual(t, hash1, hash2, "EnableESBuildForAdmin change should invalidate cache")

	// Toggling DisableSass should change the hash
	e = base()
	e.DisableSass = true
	hash3, err := e.GetContentHash()
	require.NoError(t, err)
	assert.NotEqual(t, hash1, hash3, "DisableSass change should invalidate cache")

	// Toggling NpmStrict should change the hash
	e = base()
	e.NpmStrict = true
	hash4, err := e.GetContentHash()
	require.NoError(t, err)
	assert.NotEqual(t, hash1, hash4, "NpmStrict change should invalidate cache")
}

func TestGetContentHash_NonScriptFilesInvalidateHash(t *testing.T) {
	tmpDir := t.TempDir()

	componentDir := filepath.Join(tmpDir, "Resources", "app", "administration", "src", "component")
	require.NoError(t, os.MkdirAll(componentDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "Resources", "app", "administration", "src", "main.js"), []byte("import './component';"), 0o644))

	entryFile := "Resources/app/administration/src/main.js"
	entry := &ExtensionAssetConfigEntry{
		BasePath: tmpDir + "/",
		Administration: ExtensionAssetConfigAdmin{
			Path:          "Resources/app/administration/src",
			EntryFilePath: &entryFile,
		},
	}

	for _, name := range []string{"component.html.twig", "icon.svg"} {
		file := filepath.Join(componentDir, name)
		require.NoError(t, os.WriteFile(file, []byte("v1"), 0o644))

		entry.sumOfFiles = ""
		hash1, err := entry.GetContentHash()
		require.NoError(t, err)

		require.NoError(t, os.WriteFile(file, []byte("v2"), 0o644))

		entry.sumOfFiles = ""
		hash2, err := entry.GetContentHash()
		require.NoError(t, err)
		assert.NotEqual(t, hash1, hash2, "changing %s should invalidate cache", name)
	}
}

func TestGetContentHash_FollowsSymlinks(t *testing.T) {
	cases := map[string]struct{ link, target, sourcePath string }{
		"directory inside source path": {
			link:       "src/lib",
			target:     "../shared",
			sourcePath: "src",
		},
		"source path itself": {
			link:       "linked",
			target:     "shared",
			sourcePath: "linked",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(base, "src"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(base, "shared"), 0o755))
			sharedFile := filepath.Join(base, "shared", "util.js")
			require.NoError(t, os.WriteFile(sharedFile, []byte("v1"), 0o644))
			require.NoError(t, os.Symlink(tc.target, filepath.Join(base, tc.link)))

			entry := &ExtensionAssetConfigEntry{
				BasePath: base + "/",
				AdditionalCaches: []ConfigBuildZipAssetsAdditionalCache{
					{
						Path:        "Resources/public/custom",
						SourcePaths: []string{tc.sourcePath},
					},
				},
			}

			hash1, err := entry.GetContentHash()
			require.NoError(t, err)

			entry.sumOfFiles = ""
			require.NoError(t, os.WriteFile(sharedFile, []byte("v2"), 0o644))

			hash2, err := entry.GetContentHash()
			require.NoError(t, err)
			assert.NotEqual(t, hash1, hash2, "changing a file behind a symlink should invalidate cache")
		})
	}
}

func TestCollectFiles_SkipsBrokenAndLoopingSymlinks(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "nested"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "main.js"), nil, 0o644))
	require.NoError(t, os.Symlink("..", filepath.Join(src, "nested", "up")))
	require.NoError(t, os.Symlink("missing", filepath.Join(src, "dangling")))
	require.NoError(t, os.Symlink("main.js/missing", filepath.Join(src, "through-file")))
	require.NoError(t, os.Symlink("self", filepath.Join(src, "self")))

	var files []string
	require.NoError(t, collectFiles(src, &files, nil))
	assert.ElementsMatch(t, []string{filepath.Join(src, "main.js")}, files)
}

func TestGetContentHash_AdditionalCaches_ConfigChangeInvalidatesHash(t *testing.T) {
	tmpDir := t.TempDir()

	srcDir := filepath.Join(tmpDir, "Resources", "app", "custom", "src")
	require.NoError(t, os.MkdirAll(srcDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "index.js"), []byte("hello"), 0o644))

	entry1 := &ExtensionAssetConfigEntry{
		BasePath: tmpDir + "/",
		AdditionalCaches: []ConfigBuildZipAssetsAdditionalCache{
			{
				Path:        "Resources/public/custom",
				SourcePaths: []string{"Resources/app/custom/src"},
			},
		},
	}

	hash1, err := entry1.GetContentHash()
	require.NoError(t, err)

	// Same source files, but different output path — hash must change
	entry2 := &ExtensionAssetConfigEntry{
		BasePath: tmpDir + "/",
		AdditionalCaches: []ConfigBuildZipAssetsAdditionalCache{
			{
				Path:        "Resources/public/other",
				SourcePaths: []string{"Resources/app/custom/src"},
			},
		},
	}

	hash2, err := entry2.GetContentHash()
	require.NoError(t, err)
	assert.NotEqual(t, hash1, hash2)
}

func TestGetContentHash_AdditionalCaches_SkipsNodeModules(t *testing.T) {
	tmpDir := t.TempDir()

	srcDir := filepath.Join(tmpDir, "Resources", "app", "custom", "src")
	nodeModDir := filepath.Join(srcDir, "node_modules", "pkg")
	require.NoError(t, os.MkdirAll(srcDir, 0o755))
	require.NoError(t, os.MkdirAll(nodeModDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "index.js"), []byte("hello"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(nodeModDir, "lib.js"), []byte("lib v1"), 0o644))

	entry := &ExtensionAssetConfigEntry{
		BasePath: tmpDir + "/",
		AdditionalCaches: []ConfigBuildZipAssetsAdditionalCache{
			{
				Path:        "Resources/public/custom",
				SourcePaths: []string{"Resources/app/custom/src"},
			},
		},
	}

	hash1, err := entry.GetContentHash()
	require.NoError(t, err)

	// Mutate node_modules file — hash should NOT change
	entry.sumOfFiles = ""
	require.NoError(t, os.WriteFile(filepath.Join(nodeModDir, "lib.js"), []byte("lib v2"), 0o644))

	hash2, err := entry.GetContentHash()
	require.NoError(t, err)
	assert.Equal(t, hash1, hash2)
}
