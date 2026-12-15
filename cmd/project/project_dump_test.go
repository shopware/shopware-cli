package project

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
	"github.com/shopware/shopware-cli/logging"
)

func newDumpFlagCommand(t *testing.T, flags map[string]string) *cobra.Command {
	t.Helper()

	cmd := &cobra.Command{}
	cmd.Flags().String("host", "", "")
	cmd.Flags().String("port", "", "")
	cmd.Flags().String("username", "", "")
	cmd.Flags().String("password", "", "")
	cmd.Flags().Lookup("password").NoOptDefVal = passwordFlagPrompt
	cmd.Flags().String("database", "", "")
	cmd.Flags().String("ssl-mode", "", "")
	cmd.Flags().String("ssl-ca", "", "")
	cmd.Flags().String("ssl-cert", "", "")
	cmd.Flags().String("ssl-key", "", "")
	cmd.SetContext(t.Context())

	for name, value := range flags {
		require.NoError(t, cmd.Flags().Set(name, value))
	}

	return cmd
}

// resolveAndAssembleConnectionURI resolves the executor like the dump command
// before assembling the connection.
func resolveAndAssembleConnectionURI(cmd *cobra.Command) (*mysql.Config, error) {
	_, cmdExecutor, err := resolveDumpExecutor(cmd)
	if err != nil {
		return nil, err
	}

	return assembleConnectionURI(cmd, cmdExecutor)
}

// chdirOutsideProject moves into an empty directory so the project lookup
// fails and the environment-only fallback is used.
func chdirOutsideProject(t *testing.T) {
	t.Helper()
	t.Setenv("PROJECT_ROOT", "")
	t.Chdir(t.TempDir())
}

func TestAssembleConnectionURIDefaults(t *testing.T) {
	chdirOutsideProject(t)
	t.Setenv("DATABASE_URL", "")

	cfg, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, nil))
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1:3306", cfg.Addr)
	assert.Equal(t, "root", cfg.User)
	assert.Equal(t, "root", cfg.Passwd)
	assert.Equal(t, "shopware", cfg.DBName)
}

func TestAssembleConnectionURIFlagOverrides(t *testing.T) {
	chdirOutsideProject(t)
	t.Setenv("DATABASE_URL", "")

	cfg, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{
		"host":     "db.internal",
		"port":     "3307",
		"username": "backup",
		"password": "secret",
		"database": "shop_prod",
	}))
	require.NoError(t, err)

	assert.Equal(t, "db.internal:3307", cfg.Addr)
	assert.Equal(t, "backup", cfg.User)
	assert.Equal(t, "secret", cfg.Passwd)
	assert.Equal(t, "shop_prod", cfg.DBName)
}

func TestAssembleConnectionURIEnvironmentOutsideProject(t *testing.T) {
	chdirOutsideProject(t)
	t.Setenv("DATABASE_URL", "")
	t.Setenv("SHOPWARE_CLI_NO_SYMFONY_CLI", "1")
	testhelper.WriteFile(t, ".shopware-project.yml", `
compatibility_date: "2026-01-01"
environments:
  production:
    type: local
`)
	testhelper.WriteFile(t, ".env", "DATABASE_URL=mysql://app:secret@db.example.com:3307/shop\n")

	previousEnvironmentName := environmentName
	t.Cleanup(func() { environmentName = previousEnvironmentName })

	environmentName = "production"
	cfg, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, nil))
	require.NoError(t, err)
	assert.Equal(t, "db.example.com:3307", cfg.Addr)

	environmentName = "does-not-exist"
	_, err = resolveAndAssembleConnectionURI(newDumpFlagCommand(t, nil))
	require.Error(t, err)
}

func TestAssembleConnectionURIUsernameClearsPassword(t *testing.T) {
	chdirOutsideProject(t)
	t.Setenv("DATABASE_URL", "")

	cfg, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{"username": "backup"}))
	require.NoError(t, err)

	assert.Equal(t, "backup", cfg.User)
	assert.Empty(t, cfg.Passwd)
}

func TestAnonymizationFromInstalledExtensions(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())

	tables, rules, err := anonymizationFromInstalledExtensions(ctx, nil, "")
	require.NoError(t, err)
	assert.Nil(t, tables)
	assert.Nil(t, rules)
	require.Equal(t, 1, logs.Len())
	assert.Equal(t, "No Shopware project found, --anonymize applies only the built-in rules and no extension rules", logs.All()[0].Message)

	projectRoot := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(projectRoot, "bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projectRoot, "bin", "console"), nil, 0o755))
	testhelper.WriteFile(t, filepath.Join(projectRoot, "composer.json"),
		testhelper.ComposerJSON{Require: map[string]string{"shopware/core": "6.6.0"}}.String())

	pluginDir := filepath.Join(projectRoot, "custom", "plugins", "SwagExample")
	testhelper.WriteFile(t, filepath.Join(pluginDir, "composer.json"), testhelper.PluginComposer("swag/example", "1.0.0", `Swag\Example\SwagExample`).String())
	testhelper.WriteFile(t, filepath.Join(pluginDir, ".config", "shopware-extension.yml"), `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    swag_example_token:
      access_token: "''"
  system_config:
    - SwagExample.config.clientSecret
`)

	tables, rules, err = anonymizationFromInstalledExtensions(t.Context(), executor.NewLocal(projectRoot), projectRoot)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]string{
		"swag_example_token": {"access_token": "''"},
	}, tables)
	assert.Equal(t, []shop.SystemConfigRule{
		{Key: "SwagExample.config.clientSecret", Omit: true},
	}, rules)
}

// TestAnonymizationFromInstalledExtensionsReadsSSHEnvironment reproduces
// issue #2003: a plugin installed only on the SSH host must be anonymized, a
// plugin only in the local checkout must not. The fake ssh runs the remote
// command in a local shell, so the real SSH executor and PHP are used.
func TestAnonymizationFromInstalledExtensionsReadsSSHEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake ssh binary requires a POSIX shell")
	}
	testhelper.RequireTool(t, "php")

	remoteRoot := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(remoteRoot, "custom", "plugins", "SwagSecret", "composer.json"),
		testhelper.PluginComposer("swag/secret", "1.0.0", `Swag\Secret\SwagSecret`).String())
	testhelper.WriteFile(t, filepath.Join(remoteRoot, "custom", "plugins", "SwagSecret", ".config", "shopware-extension.yml"), `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    swag_secret_token:
      access_token: "'ANONYMIZED'"
`)

	localRoot := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(localRoot, "bin", "console"), "")
	testhelper.WriteFile(t, filepath.Join(localRoot, "composer.json"),
		testhelper.ComposerJSON{Require: map[string]string{"shopware/core": "6.6.0"}}.String())
	testhelper.WriteFile(t, filepath.Join(localRoot, ".shopware-project.yml"), `
compatibility_date: "2026-01-01"
environments:
  remote:
    type: ssh
    ssh:
      host: example.com
      user: deploy
      directory: `+remoteRoot+`
`)
	testhelper.WriteFile(t, filepath.Join(localRoot, "custom", "plugins", "LocalOnly", "composer.json"),
		testhelper.PluginComposer("swag/local-only", "1.0.0", `Swag\LocalOnly\LocalOnly`).String())
	testhelper.WriteFile(t, filepath.Join(localRoot, "custom", "plugins", "LocalOnly", ".config", "shopware-extension.yml"), `
compatibility_date: "2026-01-01"
anonymize:
  tables:
    local_only_token:
      access_token: "''"
`)

	stubDir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(stubDir, "ssh"), testhelper.ShellScript(t,
		"for last; do :; done\nexec "+testhelper.CommandPath(t, "sh")+" -c \"$last\"\n"))
	require.NoError(t, os.Chmod(filepath.Join(stubDir, "ssh"), 0o755))
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	previousEnvironmentName := environmentName
	t.Cleanup(func() { environmentName = previousEnvironmentName })
	environmentName = "remote"
	t.Setenv("PROJECT_ROOT", "")
	t.Chdir(localRoot)

	projectRoot, cmdExecutor, err := resolveDumpExecutor(newDumpFlagCommand(t, nil))
	require.NoError(t, err)
	require.Equal(t, executor.TypeSSH, cmdExecutor.Type())

	tables, _, err := anonymizationFromInstalledExtensions(t.Context(), cmdExecutor, projectRoot)
	require.NoError(t, err)
	assert.Equal(t, map[string]map[string]string{
		"swag_secret_token": {"access_token": "'ANONYMIZED'"},
	}, tables)
}

func TestAssembleConnectionURIDatabaseURLInsideProject(t *testing.T) {
	projectRoot := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(projectRoot, "bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projectRoot, "bin", "console"), nil, 0o755))
	testhelper.WriteFile(t, filepath.Join(projectRoot, "composer.json"),
		testhelper.ComposerJSON{Require: map[string]string{"shopware/core": "6.6.0"}}.String())
	testhelper.WriteFile(t, filepath.Join(projectRoot, ".env"), "DATABASE_URL=mysql://app:secret@db.example.com:3307/shop\n")

	t.Setenv("PROJECT_ROOT", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("SHOPWARE_CLI_NO_SYMFONY_CLI", "1")
	t.Chdir(projectRoot)

	cfg, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{"database": "other"}))
	require.NoError(t, err)

	assert.Equal(t, "db.example.com:3307", cfg.Addr)
	assert.Equal(t, "app", cfg.User)
	assert.Equal(t, "secret", cfg.Passwd)
	assert.Equal(t, "other", cfg.DBName, "flag overrides the URL database")
}

func TestAssembleConnectionURITLSFlags(t *testing.T) {
	chdirOutsideProject(t)
	t.Setenv("DATABASE_URL", "mysql://app:pw@db.internal:3306/shop")

	cfg, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, nil))
	require.NoError(t, err)
	assert.Nil(t, cfg.TLS, "TLS stays off without configuration")

	cfg, err = resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{"ssl-mode": "REQUIRED"}))
	require.NoError(t, err)
	require.NotNil(t, cfg.TLS)
	assert.True(t, cfg.TLS.InsecureSkipVerify)

	_, err = resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{"ssl-mode": "sometimes"}))
	assert.ErrorContains(t, err, "invalid TLS mode")

	_, err = resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{"ssl-ca": filepath.Join(t.TempDir(), "missing.pem")}))
	assert.ErrorContains(t, err, "--ssl-ca")
}

func TestApplyTLSFlagsCAImpliesVerifyCA(t *testing.T) {
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	testhelper.WriteFile(t, caFile, "pem")

	dbConn := &executor.DatabaseConnection{}
	require.NoError(t, applyTLSFlags(newDumpFlagCommand(t, map[string]string{"ssl-ca": caFile}), dbConn))
	assert.Equal(t, executor.TLSModeVerifyCA, dbConn.TLS.Mode)
	assert.Equal(t, []byte("pem"), dbConn.TLS.CA)

	// An already stricter mode from DATABASE_SSL_CA is kept.
	dbConn = &executor.DatabaseConnection{TLS: executor.DatabaseTLS{Mode: executor.TLSModeVerifyIdentity}}
	require.NoError(t, applyTLSFlags(newDumpFlagCommand(t, map[string]string{"ssl-ca": caFile}), dbConn))
	assert.Equal(t, executor.TLSModeVerifyIdentity, dbConn.TLS.Mode)

	// An explicit mode wins.
	dbConn = &executor.DatabaseConnection{}
	require.NoError(t, applyTLSFlags(newDumpFlagCommand(t, map[string]string{"ssl-ca": caFile, "ssl-mode": "verify-identity"}), dbConn))
	assert.Equal(t, executor.TLSModeVerifyIdentity, dbConn.TLS.Mode)
}

func TestAssembleConnectionURIDisabledModeIgnoresUnreadableEnvCA(t *testing.T) {
	chdirOutsideProject(t)
	t.Setenv("DATABASE_URL", "mysql://app:pw@db.internal:3306/shop")
	t.Setenv("DATABASE_SSL_CA", filepath.Join(t.TempDir(), "missing.pem"))

	cfg, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{"ssl-mode": "disabled"}))
	require.NoError(t, err)
	assert.Nil(t, cfg.TLS)

	_, err = resolveAndAssembleConnectionURI(newDumpFlagCommand(t, nil))
	assert.ErrorContains(t, err, "DATABASE_SSL_CA", "without an override the environment CA is still required")
}

func TestDumpTCPOverrideBeforeSocketDiscovery(t *testing.T) {
	chdirOutsideProject(t)
	t.Setenv("DATABASE_URL", "mysql://app:secret@localhost/shop")
	php := filepath.Join(t.TempDir(), "php")
	require.NoError(t, os.WriteFile(php, []byte(testhelper.ShellScript(t, "case \"$*\" in *default_socket*) printf /tmp/discovered.sock ;; *) echo \"PHP 8.5.12\" ;; esac\n")), 0o755))
	t.Setenv("PHP_BINARY", php)
	cfg, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{"host": "127.0.0.1", "port": "3307"}))
	require.NoError(t, err)
	assert.Equal(t, "tcp", cfg.Net)
	assert.Equal(t, "127.0.0.1:3307", cfg.Addr)
}

func TestDumpTCPOverrideWithoutPHP(t *testing.T) {
	chdirOutsideProject(t)
	t.Setenv("DATABASE_URL", "mysql://app:secret@localhost/shop")
	t.Setenv("PHP_BINARY", "/nonexistent/php")
	_, err := resolveAndAssembleConnectionURI(newDumpFlagCommand(t, map[string]string{"host": "127.0.0.1", "port": "3307"}))
	require.NoError(t, err)
}
