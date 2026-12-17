package shop

import (
	"os"
	"path/filepath"
	"strings"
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

func TestUpdateEnvironmentChangesOnlyGivenSettings(t *testing.T) {
	t.Setenv("STAGING_HOST", "staging.example.com")
	path := writeEnvironmentsFixture(t)

	require.NoError(t, UpdateEnvironment(path, "staging", EnvironmentChange{
		Directory:    new("/srv/shop/current"),
		Port:         new(0),
		User:         new(""),
		IdentityFile: new("~/.ssh/deploy"),
	}))

	assert.Equal(t, `# project config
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
      directory: /srv/shop/current
      hooks:
        post:
          - echo done
      identity_file: ~/.ssh/deploy
`, readFile(t, path))
}

func TestUpdateEnvironmentWritesPortAsNumber(t *testing.T) {
	path := writeEnvironmentsFixture(t)
	t.Setenv("STAGING_HOST", "staging.example.com")

	require.NoError(t, UpdateEnvironment(path, "staging", EnvironmentChange{Port: new(2200)}))

	cfg, err := ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	assert.Equal(t, 2200, cfg.Environments["staging"].SSH.Port)
}

func TestUpdateEnvironmentResolvesReferencesWithoutWritingThem(t *testing.T) {
	t.Setenv("STAGING_HOST", "staging.example.com")
	t.Setenv("STAGING_PORT", "2222")
	path := writeEnvironmentsFixture(t)
	content := strings.Replace(environmentsFixture, "port: 2222", "port: ${STAGING_PORT}", 1)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

	require.NoError(t, UpdateEnvironment(path, "staging", EnvironmentChange{User: new("new-deploy")}))
	assert.Contains(t, readFile(t, path), "port: ${STAGING_PORT}")
	cfg, err := ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	assert.Equal(t, 2222, cfg.Environments["staging"].SSH.Port)
	assert.Equal(t, "new-deploy", cfg.Environments["staging"].SSH.User)
}

func TestUpdateEnvironmentRenames(t *testing.T) {
	path := writeEnvironmentsFixture(t)
	t.Setenv("STAGING_HOST", "staging.example.com")

	require.NoError(t, UpdateEnvironment(path, "staging", EnvironmentChange{Name: new("preprod"), URL: new("https://preprod.example.com")}))

	cfg, err := ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	assert.NotContains(t, cfg.Environments, "staging")
	assert.Equal(t, "https://preprod.example.com", cfg.Environments["preprod"].URL)
	assert.Equal(t, "deploy", cfg.Environments["preprod"].SSH.User)
}

func TestUpdateEnvironmentRejectsInvalidChange(t *testing.T) {
	t.Setenv("STAGING_HOST", "staging.example.com")
	for name, tc := range map[string]struct {
		environment string
		change      EnvironmentChange
	}{
		"unknown environment": {"production", EnvironmentChange{URL: new("https://shop.example.com")}},
		"rename to existing":  {"staging", EnvironmentChange{Name: new("local")}},
		"rename to invalid":   {"staging", EnvironmentChange{Name: new("pre prod")}},
		"removed directory":   {"staging", EnvironmentChange{Directory: new("")}},
		"removed host":        {"staging", EnvironmentChange{Host: new("")}},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeEnvironmentsFixture(t)
			require.Error(t, UpdateEnvironment(path, tc.environment, tc.change))
			assert.Equal(t, environmentsFixture, readFile(t, path))
		})
	}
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

func TestUpdateEnvironmentRejectsSSHSettingsOnNonSSHEnvironment(t *testing.T) {
	path := writeEnvironmentsFixture(t)

	for name, change := range map[string]EnvironmentChange{
		"host":          {Host: new("example.com")},
		"directory":     {Directory: new("/srv/shop")},
		"user":          {User: new("deploy")},
		"port":          {Port: new(2222)},
		"identity file": {IdentityFile: new("~/.ssh/id")},
		"php binary":    {PHPBinary: new("/usr/bin/php8.3")},
	} {
		t.Run(name, func(t *testing.T) {
			err := UpdateEnvironment(path, "local", change)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "SSH settings cannot be changed")
			assert.Equal(t, environmentsFixture, readFile(t, path))
		})
	}

	require.NoError(t, UpdateEnvironment(path, "local", EnvironmentChange{URL: new("http://localhost:8080")}))
}

func TestUpdateEnvironmentProtectsSharedAnchors(t *testing.T) {
	t.Run("anchored scalar", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "shopware-project.yml")
		const content = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    ssh:
      host: staging.example.com
      directory: &project_dir /srv/old
  production:
    type: ssh
    ssh:
      host: shop.example.com
      directory: *project_dir
`
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

		err := UpdateEnvironment(path, "staging", EnvironmentChange{Directory: new("/srv/new")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project_dir")
		assert.Equal(t, content, readFile(t, path))

		// Editing an unanchored sibling field on staging is still allowed.
		require.NoError(t, UpdateEnvironment(path, "staging", EnvironmentChange{User: new("deploy")}))
		// Editing the alias consumer replaces only production's directory.
		require.NoError(t, UpdateEnvironment(path, "production", EnvironmentChange{Directory: new("/srv/prod")}))

		cfg, err := ReadConfig(t.Context(), path, false)
		require.NoError(t, err)
		assert.Equal(t, "/srv/old", cfg.Environments["staging"].SSH.Directory)
		assert.Equal(t, "deploy", cfg.Environments["staging"].SSH.User)
		assert.Equal(t, "/srv/prod", cfg.Environments["production"].SSH.Directory)
	})

	t.Run("anchored ssh mapping", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "shopware-project.yml")
		const content = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    ssh: &shared_ssh
      host: shared.example.com
      directory: /srv/old
  production:
    type: ssh
    ssh: *shared_ssh
`
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

		err := UpdateEnvironment(path, "staging", EnvironmentChange{User: new("deploy")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "shared_ssh")
		assert.Equal(t, content, readFile(t, path))

		// Editing the alias consumer clones the shared mapping without mutating staging.
		require.NoError(t, UpdateEnvironment(path, "production", EnvironmentChange{User: new("prod-user")}))
		cfg, err := ReadConfig(t.Context(), path, false)
		require.NoError(t, err)
		assert.Empty(t, cfg.Environments["staging"].SSH.User)
		assert.Equal(t, "prod-user", cfg.Environments["production"].SSH.User)
		assert.Equal(t, "shared.example.com", cfg.Environments["production"].SSH.Host)
		assert.Equal(t, "/srv/old", cfg.Environments["production"].SSH.Directory)
	})

	t.Run("anchored environment mapping", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "shopware-project.yml")
		const content = `compatibility_date: "2026-01-01"
environments:
  staging: &shared_env
    type: ssh
    url: https://staging.example.com
    ssh:
      host: staging.example.com
      directory: /srv/old
  production:
    <<: *shared_env
    ssh:
      host: prod.example.com
      directory: /srv/prod
`
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

		err := UpdateEnvironment(path, "staging", EnvironmentChange{URL: new("https://other.example.com")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "shared_env")
		assert.Equal(t, content, readFile(t, path))
	})
}

func TestUpdateEnvironmentPreservesInheritedSSHFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shopware-project.yml")
	const content = `compatibility_date: "2026-01-01"
x-base: &base
  type: ssh
  ssh:
    host: staging.example.com
    directory: /srv/shop/current
environments:
  staging:
    <<: *base
  production:
    <<: *base
`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

	require.NoError(t, UpdateEnvironment(path, "staging", EnvironmentChange{User: new("deploy")}))

	cfg, err := ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	assert.Equal(t, "staging.example.com", cfg.Environments["staging"].SSH.Host)
	assert.Equal(t, "/srv/shop/current", cfg.Environments["staging"].SSH.Directory)
	assert.Equal(t, "deploy", cfg.Environments["staging"].SSH.User)
	// The shared base and sibling environment must stay untouched.
	assert.Empty(t, cfg.Environments["production"].SSH.User)
	assert.Equal(t, "staging.example.com", cfg.Environments["production"].SSH.Host)
}

func TestUpdateEnvironmentValidatesWithIncludesAndLocalOverride(t *testing.T) {
	t.Run("local override provides ssh fields", func(t *testing.T) {
		dir := t.TempDir()
		mainPath := filepath.Join(dir, "shopware-project.yml")
		localPath := LocalConfigFileName(mainPath)

		const mainContent = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    url: https://old.example.com
`
		const localContent = `environments:
  staging:
    ssh:
      host: staging.example.com
      directory: /srv/shop/current
`
		require.NoError(t, os.WriteFile(mainPath, []byte(mainContent), 0o644))
		require.NoError(t, os.WriteFile(localPath, []byte(localContent), 0o644))

		require.NoError(t, UpdateEnvironment(mainPath, "staging", EnvironmentChange{URL: new("https://new.example.com")}))

		assert.Contains(t, readFile(t, mainPath), "url: https://new.example.com")
		assert.NotContains(t, readFile(t, mainPath), "staging.example.com")
		assert.Equal(t, localContent, readFile(t, localPath))
	})

	t.Run("include provides ssh fields", func(t *testing.T) {
		dir := t.TempDir()
		includePath := filepath.Join(dir, "base.yml")
		mainPath := filepath.Join(dir, "shopware-project.yml")

		const includeContent = `compatibility_date: "2026-01-01"
environments:
  staging:
    ssh:
      host: staging.example.com
      directory: /srv/shop/current
`
		mainContent := `compatibility_date: "2026-01-01"
include:
  - ` + includePath + `
environments:
  staging:
    type: ssh
    url: https://old.example.com
`
		require.NoError(t, os.WriteFile(includePath, []byte(includeContent), 0o644))
		require.NoError(t, os.WriteFile(mainPath, []byte(mainContent), 0o644))

		require.NoError(t, UpdateEnvironment(mainPath, "staging", EnvironmentChange{URL: new("https://new.example.com")}))

		assert.Contains(t, readFile(t, mainPath), "url: https://new.example.com")
		assert.NotContains(t, readFile(t, mainPath), "staging.example.com")
		assert.Equal(t, includeContent, readFile(t, includePath))
	})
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

func TestAddAndRenameRejectNamesDefinedInLocalOverrideOrInclude(t *testing.T) {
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

		err = UpdateEnvironment(mainPath, "production", EnvironmentChange{Name: new("staging")})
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

		err = UpdateEnvironment(mainPath, "production", EnvironmentChange{Name: new("staging")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), includePath)
		assert.Equal(t, mainContent, readFile(t, mainPath))
	})
}

func TestRenameRejectsWhenOldNameRemainsInLocalOverrideOrInclude(t *testing.T) {
	t.Run("local override retains old name", func(t *testing.T) {
		dir := t.TempDir()
		mainPath := filepath.Join(dir, "shopware-project.yml")
		localPath := LocalConfigFileName(mainPath)

		const mainContent = `compatibility_date: "2026-01-01"
environments:
  staging:
    type: ssh
    url: https://staging.example.com
    ssh:
      host: staging.example.com
      directory: /srv/shop/current
`
		const localContent = `environments:
  staging:
    url: https://local-staging.example.com
`
		require.NoError(t, os.WriteFile(mainPath, []byte(mainContent), 0o644))
		require.NoError(t, os.WriteFile(localPath, []byte(localContent), 0o644))

		err := UpdateEnvironment(mainPath, "staging", EnvironmentChange{Name: new("preprod")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), localPath)
		assert.Equal(t, mainContent, readFile(t, mainPath))

		// Ordinary field edits on the same environment remain allowed.
		require.NoError(t, UpdateEnvironment(mainPath, "staging", EnvironmentChange{User: new("deploy")}))
	})

	t.Run("include retains old name", func(t *testing.T) {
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
  staging:
    type: ssh
    url: https://staging.example.com
    ssh:
      host: staging.example.com
      directory: /srv/shop/current
`
		require.NoError(t, os.WriteFile(includePath, []byte(includeContent), 0o644))
		require.NoError(t, os.WriteFile(mainPath, []byte(mainContent), 0o644))

		err := UpdateEnvironment(mainPath, "staging", EnvironmentChange{Name: new("preprod")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), includePath)
		assert.Equal(t, mainContent, readFile(t, mainPath))

		// Ordinary field edits on the same environment remain allowed.
		require.NoError(t, UpdateEnvironment(mainPath, "staging", EnvironmentChange{URL: new("https://new.example.com")}))
	})
}
