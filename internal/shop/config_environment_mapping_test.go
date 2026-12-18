package shop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddEnvironmentToEmptyMapping(t *testing.T) {
	for _, initial := range []string{"environments:\n", "environments: null\n", "environments: {}\n"} {
		path := filepath.Join(t.TempDir(), "project.yml")
		require.NoError(t, os.WriteFile(path, []byte(initial), 0o644))
		for range 2 {
			require.NoError(t, AddEnvironment(path, "shop", sshEnvironment("example.com", "/srv/shop")))
			assert.Regexp(t, `environments:\n +shop:\n`, readFile(t, path))
			require.NoError(t, RemoveEnvironment(path, "shop"))
		}
	}
}

func TestRemoveEnvironmentWithAliasOrNull(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project.yml")
	const content = `environments:
  production: &prod
    type: local
  staging: *prod
  empty:
`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, RemoveEnvironment(path, "empty"))
	require.NoError(t, RemoveEnvironment(path, "staging"))
	assert.Equal(t, "environments:\n  production: &prod\n    type: local\n", readFile(t, path))
}

func TestEnvironmentIndentSkipsBlockScalar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project.yml")
	const content = `description: |
        text: indented by eight
environments:
  local:
    type: local
`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, AddEnvironment(path, "shop", sshEnvironment("example.com", "/srv/shop")))
	assert.Contains(t, readFile(t, path), "environments:\n  local:\n    type: local\n  shop:\n")
}

func TestRemoveEnvironmentWithReplacedIncludeMapping(t *testing.T) {
	for _, tag := range []string{"!reset", "!override"} {
		dir := t.TempDir()
		path, inc := filepath.Join(dir, "project.yml"), filepath.Join(dir, "base.yml")
		require.NoError(t, os.WriteFile(path, []byte("include: ["+inc+"]\nenvironments:\n  staging: {type: local}\n"), 0o644))
		require.NoError(t, os.WriteFile(inc, []byte("environments:\n  staging: {type: local}\n"), 0o644))
		require.NoError(t, os.WriteFile(LocalConfigFileName(inc), []byte("environments: "+tag+" {}\n"), 0o644))
		require.NoError(t, RemoveEnvironment(path, "staging"))
	}
}
