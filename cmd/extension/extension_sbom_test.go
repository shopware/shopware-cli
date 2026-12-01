package extension

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/testhelper"
)

func writeSBOMCommandTestPlugin(t *testing.T) string {
	t.Helper()

	extDir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(extDir, "composer.json"), testhelper.ComposerJSON{
		Name:        "frosh/frosh-test",
		Type:        "shopware-platform-plugin",
		License:     "MIT",
		Version:     "1.0.0",
		Authors:     []string{"FriendsOfShopware"},
		Require:     map[string]string{"shopware/core": "~6.6.0"},
		PluginClass: `FroshTest\FroshTest`,
		Label:       map[string]string{"de-DE": "Test", "en-GB": "Test"},
		Psr4:        map[string]string{`FroshTest\`: "src/"},
	}.String())
	testhelper.WriteFile(t, filepath.Join(extDir, ".shopware-extension.yml"), `build:
  zip:
    composer:
      enabled: false
    assets:
      enabled: false
`)

	return extDir
}

func readSBOMFile(t *testing.T, path string) map[string]any {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(content, &doc))

	return doc
}

func TestExtensionSbomCommandWritesDefaultOutput(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)

	extensionSbomCmd.SetContext(t.Context())
	require.NoError(t, extensionSbomCmd.RunE(extensionSbomCmd, []string{extDir}))

	doc := readSBOMFile(t, filepath.Join(extDir, "sbom.cdx.json"))
	component := doc["metadata"].(map[string]any)["component"].(map[string]any)
	assert.Equal(t, "pkg:composer/frosh/frosh-test@1.0.0", component["purl"])
	assert.Equal(t, "FriendsOfShopware", doc["metadata"].(map[string]any)["manufacturer"].(map[string]any)["name"])
}

func TestExtensionSbomCommandRejectsUnknownFormat(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)

	extensionSbomCmd.SetContext(t.Context())
	require.NoError(t, extensionSbomCmd.Flags().Set("format", "spdx-json"))
	t.Cleanup(func() { _ = extensionSbomCmd.Flags().Set("format", extensionSBOMFormatCycloneDXJSON) })

	err := extensionSbomCmd.RunE(extensionSbomCmd, []string{extDir})
	assert.Error(t, err)
}

func TestPackageWritesAndEmbedsSBOM(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)
	workDir := t.TempDir()
	t.Chdir(workDir)

	disableGit = true
	t.Cleanup(func() { disableGit = false })

	outputDir := filepath.Join(workDir, "dist")
	extensionPackageCmd.SetContext(t.Context())
	for flag, value := range map[string]string{
		"output-directory":  outputDir,
		"overwrite-version": "1.4.2",
		"sbom":              "true",
	} {
		require.NoError(t, extensionPackageCmd.Flags().Set(flag, value))
	}
	t.Cleanup(func() {
		_ = extensionPackageCmd.Flags().Set("output-directory", "")
		_ = extensionPackageCmd.Flags().Set("overwrite-version", "")
		_ = extensionPackageCmd.Flags().Set("sbom", "false")
	})

	require.NoError(t, extensionPackageCmd.RunE(extensionPackageCmd, []string{extDir}))

	// The sidecar describes the packaged files, including the overwritten version.
	doc := readSBOMFile(t, filepath.Join(outputDir, "FroshTest.cdx.json"))
	component := doc["metadata"].(map[string]any)["component"].(map[string]any)
	assert.Equal(t, "1.4.2", component["version"])

	reader, err := zip.OpenReader(filepath.Join(outputDir, "FroshTest.zip"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() })

	names := make([]string, 0, len(reader.File))
	for _, file := range reader.File {
		names = append(names, file.Name)
	}
	require.Contains(t, names, "FroshTest/sbom.cdx.json")

	// Sidecar and embedded copy are the same document.
	embedded, err := reader.Open("FroshTest/sbom.cdx.json")
	require.NoError(t, err)
	t.Cleanup(func() { _ = embedded.Close() })

	var embeddedDoc map[string]any
	require.NoError(t, json.NewDecoder(embedded).Decode(&embeddedDoc))
	assert.Equal(t, doc, embeddedDoc)

	// The source folder stays untouched.
	assert.NoFileExists(t, filepath.Join(extDir, "sbom.cdx.json"))
}

func TestPackageSBOMUsesOverwrittenAppVersion(t *testing.T) {
	extDir := testhelper.NewApp(t, "FroshApp")
	// A named composer.json of the app's backend must not replace the app identity.
	testhelper.WriteFile(t, filepath.Join(extDir, "composer.json"), `{"name": "acme/app-backend", "version": "1.0.0"}`)
	testhelper.WriteFile(t, filepath.Join(extDir, ".shopware-extension.yml"), `build:
  zip:
    composer:
      enabled: false
    assets:
      enabled: false
`)
	workDir := t.TempDir()
	t.Chdir(workDir)

	disableGit = true
	t.Cleanup(func() { disableGit = false })

	outputDir := filepath.Join(workDir, "dist")
	extensionPackageCmd.SetContext(t.Context())
	for flag, value := range map[string]string{
		"output-directory":  outputDir,
		"overwrite-version": "2.3.4",
		"sbom":              "true",
	} {
		require.NoError(t, extensionPackageCmd.Flags().Set(flag, value))
	}
	t.Cleanup(func() {
		_ = extensionPackageCmd.Flags().Set("output-directory", "")
		_ = extensionPackageCmd.Flags().Set("overwrite-version", "")
		_ = extensionPackageCmd.Flags().Set("sbom", "false")
	})

	require.NoError(t, extensionPackageCmd.RunE(extensionPackageCmd, []string{extDir}))

	doc := readSBOMFile(t, filepath.Join(outputDir, "FroshApp.cdx.json"))
	component := doc["metadata"].(map[string]any)["component"].(map[string]any)
	assert.Equal(t, "FroshApp", component["name"])
	assert.Equal(t, "2.3.4", component["version"])
}

func TestPackageKeepsPreviousSidecarWhenZipFails(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)
	workDir := t.TempDir()
	t.Chdir(workDir)

	disableGit = true
	t.Cleanup(func() { disableGit = false })

	outputDir := filepath.Join(workDir, "dist")
	sidecar := filepath.Join(outputDir, "FroshTest.cdx.json")
	require.NoError(t, os.MkdirAll(filepath.Join(outputDir, "FroshTest.zip"), 0o755))
	require.NoError(t, os.WriteFile(sidecar, []byte("previous"), 0o644))

	extensionPackageCmd.SetContext(t.Context())
	require.NoError(t, extensionPackageCmd.Flags().Set("output-directory", outputDir))
	require.NoError(t, extensionPackageCmd.Flags().Set("sbom", "true"))
	t.Cleanup(func() {
		_ = extensionPackageCmd.Flags().Set("output-directory", "")
		_ = extensionPackageCmd.Flags().Set("sbom", "false")
	})

	// A directory in place of the ZIP makes CreateZip fail.
	err := extensionPackageCmd.RunE(extensionPackageCmd, []string{extDir})
	require.ErrorContains(t, err, "create zip file:")

	content, err := os.ReadFile(sidecar)
	require.NoError(t, err)
	assert.Equal(t, "previous", string(content))

	entries, err := os.ReadDir(outputDir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	assert.ElementsMatch(t, []string{"FroshTest.zip", "FroshTest.cdx.json"}, names)
}

func TestPackageSidecarOnlyDropsStaleEmbeddedSBOM(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)
	// Left over from an earlier extension sbom run.
	testhelper.WriteFile(t, filepath.Join(extDir, "sbom.cdx.json"), `{"stale": true}`)
	workDir := t.TempDir()
	t.Chdir(workDir)

	disableGit = true
	t.Cleanup(func() { disableGit = false })

	outputDir := filepath.Join(workDir, "dist")
	extensionPackageCmd.SetContext(t.Context())
	require.NoError(t, extensionPackageCmd.Flags().Set("output-directory", outputDir))
	require.NoError(t, extensionPackageCmd.Flags().Set("sbom", "true"))
	require.NoError(t, extensionPackageCmd.Flags().Set("no-sbom", "true"))
	t.Cleanup(func() {
		_ = extensionPackageCmd.Flags().Set("output-directory", "")
		_ = extensionPackageCmd.Flags().Set("sbom", "false")
		_ = extensionPackageCmd.Flags().Set("no-sbom", "false")
	})

	require.NoError(t, extensionPackageCmd.RunE(extensionPackageCmd, []string{extDir}))

	reader, err := zip.OpenReader(filepath.Join(outputDir, "FroshTest.zip"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() })

	for _, file := range reader.File {
		assert.NotEqual(t, "FroshTest/sbom.cdx.json", file.Name)
	}

	// The source file stays.
	assert.FileExists(t, filepath.Join(extDir, "sbom.cdx.json"))
	assert.FileExists(t, filepath.Join(outputDir, "FroshTest.cdx.json"))
}

// packageSBOMTestPlugin runs extension package for the test plugin with the
// given flags and returns the output directory.
func packageSBOMTestPlugin(t *testing.T, extDir string, flags ...string) (string, error) {
	t.Helper()

	workDir := t.TempDir()
	t.Chdir(workDir)

	disableGit = true
	t.Cleanup(func() { disableGit = false })

	outputDir := filepath.Join(workDir, "dist")
	extensionPackageCmd.SetContext(t.Context())
	require.NoError(t, extensionPackageCmd.Flags().Set("output-directory", outputDir))
	t.Cleanup(func() { _ = extensionPackageCmd.Flags().Set("output-directory", "") })

	for _, flag := range flags {
		require.NoError(t, extensionPackageCmd.Flags().Set(flag, "true"))
		t.Cleanup(func() { _ = extensionPackageCmd.Flags().Set(flag, "false") })
	}

	return outputDir, extensionPackageCmd.RunE(extensionPackageCmd, []string{extDir})
}

func zipFileNames(t *testing.T, path string) []string {
	t.Helper()

	reader, err := zip.OpenReader(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = reader.Close() })

	names := make([]string, 0, len(reader.File))
	for _, file := range reader.File {
		names = append(names, file.Name)
	}

	return names
}

func TestPackageEmbedsSBOMByDefault(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)

	outputDir, err := packageSBOMTestPlugin(t, extDir)
	require.NoError(t, err)

	assert.Contains(t, zipFileNames(t, filepath.Join(outputDir, "FroshTest.zip")), "FroshTest/sbom.cdx.json")
	// No sidecar unless --sbom is set.
	assert.NoFileExists(t, filepath.Join(outputDir, "FroshTest.cdx.json"))
	assert.NoFileExists(t, filepath.Join(extDir, "sbom.cdx.json"))
}

func TestPackageNoSBOMLeavesPackageUntouched(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)

	outputDir, err := packageSBOMTestPlugin(t, extDir, "no-sbom")
	require.NoError(t, err)

	assert.NotContains(t, zipFileNames(t, filepath.Join(outputDir, "FroshTest.zip")), "FroshTest/sbom.cdx.json")
	assert.NoFileExists(t, filepath.Join(outputDir, "FroshTest.cdx.json"))
}

func TestPackageNoSBOMKeepsOwnSBOMFile(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)
	// A file the vendor ships on purpose, for example from another tool.
	testhelper.WriteFile(t, filepath.Join(extDir, "sbom.cdx.json"), `{"own": true}`)

	outputDir, err := packageSBOMTestPlugin(t, extDir, "no-sbom")
	require.NoError(t, err)

	assert.Contains(t, zipFileNames(t, filepath.Join(outputDir, "FroshTest.zip")), "FroshTest/sbom.cdx.json")
}

func writeNpmLockfileVersion1(t *testing.T, extDir string) {
	t.Helper()

	testhelper.WriteFile(t, filepath.Join(extDir, "src", "Resources", "app", "administration", "package-lock.json"), `{"lockfileVersion": 1, "dependencies": {}}`)
}

func TestPackageDefaultSBOMFailureIsAWarning(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)
	writeNpmLockfileVersion1(t, extDir)
	// Would describe another build, so it must not be shipped instead.
	testhelper.WriteFile(t, filepath.Join(extDir, "sbom.cdx.json"), `{"stale": true}`)

	outputDir, err := packageSBOMTestPlugin(t, extDir)
	require.NoError(t, err)

	names := zipFileNames(t, filepath.Join(outputDir, "FroshTest.zip"))
	assert.Contains(t, names, "FroshTest/composer.json")
	assert.NotContains(t, names, "FroshTest/sbom.cdx.json")
}

func TestPackageRequestedSBOMFailureIsAnError(t *testing.T) {
	extDir := writeSBOMCommandTestPlugin(t)
	writeNpmLockfileVersion1(t, extDir)

	outputDir, err := packageSBOMTestPlugin(t, extDir, "sbom")
	require.ErrorContains(t, err, "cannot generate SBOM:")

	assert.NoFileExists(t, filepath.Join(outputDir, "FroshTest.zip"))
	assert.NoFileExists(t, filepath.Join(outputDir, "FroshTest.cdx.json"))
}
