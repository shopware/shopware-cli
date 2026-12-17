package shop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const environmentsFixture = `# project config
compatibility_date: "2026-01-01"
environments:
  local:
    type: local
    url: http://localhost:8000 # dev shop
  staging:
    type: ssh
    url: https://staging.example.com
    ssh:
      host: ${STAGING_HOST}
      # deploy user
      user: deploy
      port: 2222
      directory: /var/www/shop/current
      hooks:
        post:
          - echo done
`

func writeEnvironmentsFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shopware-project.yml")
	require.NoError(t, os.WriteFile(path, []byte(environmentsFixture), 0o644))
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(content)
}

func sshEnvironment(host, directory string) *EnvironmentConfig {
	return &EnvironmentConfig{Type: "ssh", URL: "https://" + host, SSH: &EnvironmentSSHConfig{Host: host, Directory: directory}}
}

func TestAddEnvironmentKeepsTheRestOfTheFile(t *testing.T) {
	path := writeEnvironmentsFixture(t)

	require.NoError(t, AddEnvironment(path, "preprod", sshEnvironment("preprod.example.com", "/srv/shop/current")))

	assert.Equal(t, environmentsFixture+`  preprod:
    type: ssh
    url: https://preprod.example.com
    ssh:
      host: preprod.example.com
      directory: /srv/shop/current
`, readFile(t, path))

	t.Setenv("STAGING_HOST", "staging.example.com")
	cfg, err := ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	assert.Equal(t, "preprod.example.com", cfg.Environments["preprod"].SSH.Host)
}

func TestAddEnvironmentCreatesEnvironmentsKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shopware-project.yml")
	require.NoError(t, os.WriteFile(path, []byte("compatibility_date: \"2026-01-01\"\n"), 0o644))

	require.NoError(t, AddEnvironment(path, "production", sshEnvironment("shop.example.com", "/srv/shop/current")))

	cfg, err := ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	assert.Equal(t, "/srv/shop/current", cfg.Environments["production"].SSH.Directory)
}

func TestAddEnvironmentRejectsInvalidInput(t *testing.T) {
	for name, tc := range map[string]struct {
		name string
		env  *EnvironmentConfig
	}{
		"existing name":     {"staging", sshEnvironment("other.example.com", "/srv/shop")},
		"name with space":   {"pre prod", sshEnvironment("other.example.com", "/srv/shop")},
		"leading dash":      {"-prod", sshEnvironment("other.example.com", "/srv/shop")},
		"missing directory": {"preprod", sshEnvironment("other.example.com", "")},
		"missing ssh":       {"preprod", &EnvironmentConfig{Type: "ssh"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeEnvironmentsFixture(t)
			require.Error(t, AddEnvironment(path, tc.name, tc.env))
			assert.Equal(t, environmentsFixture, readFile(t, path))
		})
	}
}

func TestAddEnvironmentRequiresConfigFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yml")
	require.Error(t, AddEnvironment(path, "preprod", sshEnvironment("preprod.example.com", "/srv/shop")))
	assert.NoFileExists(t, path)
}

func TestRemoveEnvironment(t *testing.T) {
	path := writeEnvironmentsFixture(t)

	require.NoError(t, RemoveEnvironment(path, "staging"))

	assert.Equal(t, `# project config
compatibility_date: "2026-01-01"
environments:
  local:
    type: local
    url: http://localhost:8000 # dev shop
`, readFile(t, path))

	require.Error(t, RemoveEnvironment(path, "staging"))
}

func TestRemoveEnvironmentRejectsRemovingAnAnchorUsedByAnotherEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shopware-project.yml")
	const content = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    ssh:
      host: staging.example.com
      directory: &project_dir /srv/shop/current
  production:
    type: ssh
    ssh:
      host: shop.example.com
      directory: *project_dir
`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

	require.Error(t, RemoveEnvironment(path, "staging"))
	assert.Equal(t, content, readFile(t, path))
	require.NoError(t, RemoveEnvironment(path, "production"))
	require.NoError(t, RemoveEnvironment(path, "staging"))
}

func TestRemoveEnvironmentRejectsLocalOverrideDefinitions(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "shopware-project.yml")
	localPath := LocalConfigFileName(mainPath)

	require.NoError(t, os.WriteFile(mainPath, []byte(environmentsFixture), 0o644))
	const localContent = `environments:
  staging:
    type: ssh
    url: https://local-staging.example.com
    ssh:
      host: local-staging.example.com
      directory: /srv/local/current
`
	require.NoError(t, os.WriteFile(localPath, []byte(localContent), 0o644))

	err := RemoveEnvironment(mainPath, "staging")
	require.Error(t, err)
	assert.Contains(t, err.Error(), localPath)
	assert.Equal(t, environmentsFixture, readFile(t, mainPath))

	// Removing an environment not defined in the local override still succeeds.
	require.NoError(t, RemoveEnvironment(mainPath, "local"))
}

func TestRemoveEnvironmentRejectsIncludedDefinitions(t *testing.T) {
	dir := t.TempDir()
	includePath := filepath.Join(dir, "base.yml")
	mainPath := filepath.Join(dir, "shopware-project.yml")

	const includeContent = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    ssh:
      host: staging.example.com
      directory: /srv/shop/current
`
	mainContent := `compatibility_date: "2026-01-01"
include:
  - ` + includePath + `
environments:
  local:
    type: local
    url: http://localhost:8000
  staging:
    type: ssh
    url: https://staging.example.com
`
	require.NoError(t, os.WriteFile(includePath, []byte(includeContent), 0o644))
	require.NoError(t, os.WriteFile(mainPath, []byte(mainContent), 0o644))

	err := RemoveEnvironment(mainPath, "staging")
	require.Error(t, err)
	assert.Contains(t, err.Error(), includePath)
	assert.Equal(t, mainContent, readFile(t, mainPath))

	// Removing an environment defined only in the main config still succeeds.
	require.NoError(t, RemoveEnvironment(mainPath, "local"))
}

func TestAddRejectsNamesDefinedInLocalOverrideOrInclude(t *testing.T) {
	t.Run("local override collision", func(t *testing.T) {
		dir := t.TempDir()
		mainPath := filepath.Join(dir, "shopware-project.yml")
		localPath := LocalConfigFileName(mainPath)

		const mainContent = `compatibility_date: "2026-01-01"
environments:
  production:
    type: ssh
    url: https://prod.example.com
    ssh:
      host: prod.example.com
      directory: /srv/prod/current
`
		const localContent = `environments:
  staging:
    type: ssh
    ssh:
      host: override.example.com
      directory: /srv/override/current
`
		require.NoError(t, os.WriteFile(mainPath, []byte(mainContent), 0o644))
		require.NoError(t, os.WriteFile(localPath, []byte(localContent), 0o644))

		err := AddEnvironment(mainPath, "staging", sshEnvironment("requested.example.com", "/srv/requested/current"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), localPath)
		assert.Equal(t, mainContent, readFile(t, mainPath))

		// An unused name still succeeds.
		require.NoError(t, AddEnvironment(mainPath, "preprod", sshEnvironment("preprod.example.com", "/srv/preprod/current")))
	})

	t.Run("include collision", func(t *testing.T) {
		dir := t.TempDir()
		includePath := filepath.Join(dir, "base.yml")
		mainPath := filepath.Join(dir, "shopware-project.yml")

		const includeContent = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    ssh:
      host: base.example.com
      directory: /srv/base/current
`
		mainContent := `compatibility_date: "2026-01-01"
include:
  - ` + includePath + `
environments:
  production:
    type: ssh
    url: https://prod.example.com
    ssh:
      host: prod.example.com
      directory: /srv/prod/current
`
		require.NoError(t, os.WriteFile(includePath, []byte(includeContent), 0o644))
		require.NoError(t, os.WriteFile(mainPath, []byte(mainContent), 0o644))

		err := AddEnvironment(mainPath, "staging", sshEnvironment("requested.example.com", "/srv/requested/current"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), includePath)
		assert.Equal(t, mainContent, readFile(t, mainPath))
	})
}
