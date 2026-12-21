package shop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateEnvironmentRejectsOverriddenSettings(t *testing.T) {
	t.Setenv("STAGING_HOST", "staging.example.com")
	for _, source := range []string{"local", "include"} {
		t.Run(source, func(t *testing.T) {
			path := writeEnvironmentsFixture(t)
			external := LocalConfigFileName(path)
			if source == "include" {
				external = filepath.Join(filepath.Dir(path), "included.yml")
				require.NoError(t, os.WriteFile(path, []byte("include: ["+external+"]\n"+environmentsFixture), 0o644))
			}
			const override = `environments:
  staging:
    type: ssh
    url: https://override.example.com
    ssh:
      host: override.example.com
      directory: /srv/override
      port: 2223
      user: other
      identity_file: other-key
      php_binary: other-php
`
			require.NoError(t, os.WriteFile(external, []byte(override), 0o644))
			before := readFile(t, path)
			for field, change := range map[string]EnvironmentChange{
				"url":               {URL: new("https://new.example.com")},
				"ssh.host":          {Host: new("new.example.com")},
				"ssh.port":          {Port: new(2224)},
				"ssh.directory":     {Directory: new("/srv/new")},
				"ssh.user":          {User: new("")},
				"ssh.identity_file": {IdentityFile: new("new-key")},
				"ssh.php_binary":    {PHPBinary: new("new-php")},
			} {
				err := UpdateEnvironment(path, "staging", change)
				require.ErrorContains(t, err, field)
				assert.NotContains(t, err.Error(), "other-key")
				assert.Equal(t, before, readFile(t, path))
				assert.Equal(t, override, readFile(t, external))
			}
		})
	}
}

func TestUpdateEnvironmentRejectsInheritedRenameTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project.yml")
	const content = `environments:
  <<: {production: {type: local}}
  staging: {type: docker}
`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	err := UpdateEnvironment(path, "staging", EnvironmentChange{Name: new("production")})
	require.ErrorContains(t, err, "already exists")
	assert.Equal(t, content, readFile(t, path))
}
