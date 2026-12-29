package orchestration_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
)

func TestMissingPath(t *testing.T) {
	isolateHost(t)

	project, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	source := filepath.Join(project, "plugins", "Demo")
	shared := filepath.Join(project, "shared")
	inside, outside := filepath.Join(source, "inside"), filepath.Join(source, "outside")

	require.NoError(t, os.MkdirAll(source, 0o755))
	require.NoError(t, os.Mkdir(shared, 0o755))
	require.NoError(t, os.Symlink(source, inside))
	require.NoError(t, os.Symlink(shared, outside))

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, source, nil)
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		path     string
		expected string
	}{
		"mounted":                  {path: source},
		"link to a mounted path":   {path: inside},
		"link to another path":     {path: outside, expected: shared},
		"not mounted":              {path: shared, expected: shared},
		"directory above a mount":  {path: filepath.Dir(source), expected: filepath.Dir(source)},
		"directory of the machine": {path: "/etc", expected: "/etc"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.expected, orchestration.MissingPath(options.Mounts, tc.path))
		})
	}
}
