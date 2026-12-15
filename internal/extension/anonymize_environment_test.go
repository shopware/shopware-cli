package extension

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/testhelper"
	"github.com/shopware/shopware-cli/logging"
)

const environmentRoot = "/var/www/shop"

// scriptExecutor runs a shell script instead of PHP, to fake the output of
// projectFilesPHP in an environment that is not local.
type scriptExecutor struct {
	executor.Executor
	script string
}

func (s scriptExecutor) Type() string {
	return "fake"
}

func (s scriptExecutor) NormalizePath(string) string {
	return environmentRoot
}

func (s scriptExecutor) PHPCommand(ctx context.Context, _ ...string) *executor.Process {
	return &executor.Process{Cmd: exec.CommandContext(ctx, "sh", "-c", s.script)}
}

// recordingExecutor records the arguments of PHPCommand.
type recordingExecutor struct {
	scriptExecutor
	args *[]string
}

func (r recordingExecutor) PHPCommand(ctx context.Context, args ...string) *executor.Process {
	*r.args = args

	return r.scriptExecutor.PHPCommand(ctx, args...)
}

// anonymizeTestProject builds a project with an extension in every location
// FindExtensionsFromProject scans, the three config locations, and folders
// that discovery must skip. Directories where a config belongs that discovery
// does not read must not stop the scan.
func anonymizeTestProject(t *testing.T) string {
	t.Helper()

	project := testhelper.NewProject(t).
		File("composer.lock", testhelper.ComposerLock(
			testhelper.LockPackage{Name: "swag/vendor-plugin", Version: "2.0.0", Type: "shopware-platform-plugin"},
			testhelper.LockPackage{Name: "swag/vendor-app", Version: "1.0.0", Type: "shopware-app"},
			testhelper.LockPackage{Name: "swag/vendor-bundle", Version: "1.0.0", Type: "shopware-bundle"},
			testhelper.LockPackage{Name: "swag/not-installed", Version: "1.0.0", Type: "shopware-platform-plugin"},
			testhelper.LockPackage{Name: "swag/library", Version: "1.0.0", Type: "library"},
		)).
		VendorPackage("swag/vendor-plugin", testhelper.PluginComposer("swag/vendor-plugin", "", `Swag\VendorPlugin\VendorPlugin`)).
		File("vendor/swag/vendor-plugin/.config/shopware-extension.yml", anonymizeConfig("vendor_plugin_token")).
		File("vendor/swag/vendor-app/manifest.xml", testhelper.NewAppManifest("VendorApp").String()).
		File("vendor/swag/vendor-app/.shopware-extension.yml", anonymizeConfig("vendor_app_token")).
		VendorPackage("swag/vendor-bundle", testhelper.ComposerJSON{
			Name:  "swag/vendor-bundle",
			Type:  "shopware-bundle",
			Extra: map[string]any{"shopware-bundle-name": "VendorBundle"},
		}).
		File("vendor/swag/vendor-bundle/.shopware-extension.yaml", anonymizeConfig("vendor_bundle_token")).
		File("vendor/swag/library/composer.json", `{"name": "swag/library"}`).
		File("custom/static-plugins/StaticPlugin/composer.json", testhelper.PluginComposer("swag/static-plugin", "1.0.0", `Swag\StaticPlugin\StaticPlugin`).String()).
		File("custom/static-plugins/StaticPlugin/.config/shopware-extension.yml", anonymizeConfig("static_plugin_token")).
		File("custom/plugins/NoConfigPlugin/composer.json", testhelper.PluginComposer("swag/no-config", "1.0.0", `Swag\NoConfig\NoConfigPlugin`).String()).
		File("custom/plugins/not-an-extension/README.md", "").
		File("custom/plugins/stray-file.txt", "").
		File("packages/LinkedPlugin/composer.json", testhelper.PluginComposer("swag/linked", "1.0.0", `Swag\Linked\LinkedPlugin`).String()).
		File("packages/LinkedPlugin/.config/shopware-extension.yml", anonymizeConfig("linked_plugin_token")).
		File("custom/apps/LocalApp/manifest.xml", testhelper.NewAppManifest("LocalApp").String()).
		File("custom/apps/LocalApp/.config/shopware-extension.yml", anonymizeConfig("local_app_token")).
		Root

	writePlugin(t, project, "AaaPlugin", `Swag\Aaa\AaaPlugin`, `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    aaa_token:
      access_token: "''"
  system_config:
    - Aaa.config.secret
`)
	require.NoError(t, os.Symlink(filepath.Join(project, "packages", "LinkedPlugin"), filepath.Join(project, "custom", "plugins", "LinkedPlugin")))
	// An unused config location of an extension and a config in a folder that
	// is not an extension.
	require.NoError(t, os.Mkdir(filepath.Join(project, "custom", "static-plugins", "StaticPlugin", ".shopware-extension.yml"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(project, "custom", "plugins", "not-an-extension", ".config", "shopware-extension.yml"), 0o755))

	return project
}

func base64String(content string) string {
	return base64.StdEncoding.EncodeToString([]byte(content))
}

func anonymizeConfig(table string) string {
	return `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    ` + table + `:
      secret: "''"
`
}

func TestCollectAnonymizationWithPHPMatchesLocalScan(t *testing.T) {
	testhelper.RequireTool(t, "php")
	project := anonymizeTestProject(t)

	expected, err := CollectAnonymization(t.Context(), project)
	require.NoError(t, err)
	require.Len(t, expected.Tables, 7)

	actual, err := collectAnonymizationWithPHP(t.Context(), executor.NewLocal(project), environmentRoot)
	require.NoError(t, err)
	assert.Equal(t, expected, actual)
}

func TestCollectAnonymizationWithPHPReportsEnvironmentPaths(t *testing.T) {
	testhelper.RequireTool(t, "php")
	project := testhelper.NewProject(t).Root
	writePlugin(t, project, "NoDatePlugin", `Swag\NoDate\NoDatePlugin`, `
anonymize:
  tables:
    no_date_token:
      secret: "''"
`)

	core, logs := observer.New(zap.WarnLevel)
	ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())

	_, err := collectAnonymizationWithPHP(ctx, executor.NewLocal(project), environmentRoot)
	require.NoError(t, err)
	require.Equal(t, 1, logs.Len())
	assert.Contains(t, logs.All()[0].Message, "Config /var/www/shop/custom/plugins/NoDatePlugin/.config/shopware-extension.yml is missing compatibility_date")

	writePlugin(t, project, "BrokenPlugin", `Swag\Broken\BrokenPlugin`, "anonymize: [")

	_, err = collectAnonymizationWithPHP(t.Context(), executor.NewLocal(project), environmentRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "file: /var/www/shop/custom/plugins/BrokenPlugin/.config/shopware-extension.yml")
	assert.NotContains(t, err.Error(), "shopware-cli-anonymize-")

	var configErr *ConfigError
	assert.ErrorAs(t, err, &configErr)
}

// A folder that cannot be listed or searched must stop the scan, as the files
// in it would otherwise look missing and their rules would be skipped.
func TestCollectAnonymizationWithPHPFailsOnUnreadableFolder(t *testing.T) {
	testhelper.RequireTool(t, "php")
	if os.Geteuid() == 0 {
		t.Skip("root can read folders without permissions")
	}

	testCases := []struct {
		name    string
		folder  string
		mode    os.FileMode
		message string
	}{
		{name: "unlistable plugins folder", folder: "custom/plugins", mode: 0o000, message: "cannot read custom/plugins"},
		{name: "unsearchable plugins folder", folder: "custom/plugins", mode: 0o644, message: "cannot read custom/plugins"},
		{name: "unsearchable custom folder", folder: "custom", mode: 0o000, message: "cannot read custom"},
		{name: "unsearchable extension folder", folder: "custom/plugins/AaaPlugin", mode: 0o644, message: "cannot read custom/plugins/AaaPlugin"},
		{name: "unsearchable config folder", folder: "custom/plugins/AaaPlugin/.config", mode: 0o000, message: "cannot read custom/plugins/AaaPlugin/.config"},
		{name: "unsearchable vendor folder", folder: "vendor", mode: 0o000, message: "cannot read vendor"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			project := testhelper.NewProject(t).
				File("composer.lock", testhelper.ComposerLock(testhelper.LockPackage{Name: "swag/vendor-plugin", Version: "1.0.0", Type: "shopware-platform-plugin"})).
				VendorPackage("swag/vendor-plugin", testhelper.PluginComposer("swag/vendor-plugin", "1.0.0", `Swag\VendorPlugin\VendorPlugin`)).
				Root
			writePlugin(t, project, "AaaPlugin", `Swag\Aaa\AaaPlugin`, anonymizeConfig("aaa_token"))
			folder := filepath.Join(project, filepath.FromSlash(tc.folder))
			require.NoError(t, os.Chmod(folder, tc.mode))
			t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })

			_, err := collectAnonymizationWithPHP(t.Context(), executor.NewLocal(project), environmentRoot)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot read extensions in /var/www/shop")
			assert.Contains(t, err.Error(), tc.message)
		})
	}
}

func TestCollectAnonymizationWithPHPFailsOnConfigDirectoryLikeLocalScan(t *testing.T) {
	testhelper.RequireTool(t, "php")
	project := testhelper.NewProject(t).Root
	writePlugin(t, project, "AaaPlugin", `Swag\Aaa\AaaPlugin`, anonymizeConfig("aaa_token"))
	config := filepath.Join(project, "custom", "plugins", "AaaPlugin", ".config", "shopware-extension.yml")
	require.NoError(t, os.Remove(config))
	require.NoError(t, os.Mkdir(config, 0o755))

	_, err := CollectAnonymization(t.Context(), project)
	require.Error(t, err, "the local scan must fail as well")

	_, err = collectAnonymizationWithPHP(t.Context(), executor.NewLocal(project), environmentRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "/var/www/shop/custom/plugins/AaaPlugin/.config/shopware-extension.yml")
	assert.NotContains(t, err.Error(), "shopware-cli-anonymize-")

	var configErr *ConfigError
	assert.ErrorAs(t, err, &configErr)
}

// The script must not pass through the quoting of a remote login shell, as csh
// rejects newlines in quotes and expands "!" even in single quotes.
func TestCollectAnonymizationFromEnvironmentSendsScriptOnStdin(t *testing.T) {
	testhelper.RequireTool(t, "sh")
	var args []string
	environment := recordingExecutor{
		scriptExecutor: scriptExecutor{script: `test "$(head -n 1)" = '<?php' && echo '{"dirs": [], "files": {}}'`},
		args:           &args,
	}

	_, err := CollectAnonymizationFromEnvironment(t.Context(), environment, "/local/project")
	require.NoError(t, err)
	for _, arg := range args {
		assert.NotContains(t, arg, "\n")
		assert.NotContains(t, arg, "!")
	}
}

func TestCollectAnonymizationFromEnvironmentFailsOnBrokenOutput(t *testing.T) {
	testhelper.RequireTool(t, "sh")

	testCases := []struct {
		name    string
		script  string
		message string
	}{
		{
			name:    "failing command",
			script:  "echo 'php: command not found' >&2; exit 127",
			message: "cannot read extensions in /var/www/shop: exit status 127: php: command not found",
		},
		{
			name:    "unexpected output",
			script:  "echo 'Deprecated: something'",
			message: "cannot read extensions in /var/www/shop: unexpected output",
		},
		{
			name:    "path outside the project",
			script:  `echo '{"dirs": [], "files": {"../escape": ""}}'`,
			message: "cannot mirror extensions in /var/www/shop",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rules, err := CollectAnonymizationFromEnvironment(t.Context(), scriptExecutor{script: tc.script}, "/local/project")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.message)
			assert.Empty(t, rules.Tables)
		})
	}
}

func TestCollectAnonymizationFromEnvironmentUsesEnvironmentFiles(t *testing.T) {
	testhelper.RequireTool(t, "sh")
	// The environment has a plugin the local project does not have.
	script := `echo '{"dirs": ["custom/plugins/SwagSecret"], "files": {` +
		`"custom/plugins/SwagSecret/composer.json": "` + base64String(testhelper.PluginComposer("swag/secret", "1.0.0", `Swag\Secret\SwagSecret`).String()) + `",` +
		`"custom/plugins/SwagSecret/.config/shopware-extension.yml": "` + base64String(anonymizeConfig("swag_secret_token")) + `"}}'`

	localProject := testhelper.NewProject(t).Root
	writePlugin(t, localProject, "LocalOnlyPlugin", `Swag\LocalOnly\LocalOnlyPlugin`, anonymizeConfig("local_only_token"))

	rules, err := CollectAnonymizationFromEnvironment(t.Context(), scriptExecutor{script: script}, localProject)
	require.NoError(t, err)
	assert.Equal(t, map[string]ColumnSQLMap{"swag_secret_token": {"secret": "''"}}, rules.Tables)
}

func TestCollectAnonymizationFromEnvironmentScansLocalRoot(t *testing.T) {
	project := testhelper.NewProject(t).Root
	writePlugin(t, project, "AaaPlugin", `Swag\Aaa\AaaPlugin`, anonymizeConfig("aaa_token"))

	for _, cmdExecutor := range []executor.Executor{executor.NewLocal(project), &executor.DockerExecutor{}} {
		rules, err := CollectAnonymizationFromEnvironment(t.Context(), cmdExecutor, project)
		require.NoError(t, err)
		assert.Equal(t, map[string]ColumnSQLMap{"aaa_token": {"secret": "''"}}, rules.Tables)
	}
}
