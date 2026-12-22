package orchestration_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/system"
)

func TestWorkspaceIsMountedAtItsOwnPath(t *testing.T) {
	source, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	isolateHost(t)

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, source)

	require.NoError(t, err)
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: source, Target: source})
	assert.Equal(t, system.ProjectUserSpec(source), options.User)
	assert.NotEmpty(t, options.Image, "the defaults of the CLI image are kept")
}

func TestWorkingDirectoryOutsideTheSourceIsReadOnly(t *testing.T) {
	source, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	isolateHost(t)

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, directory)

	require.NoError(t, err)
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: source, Target: source})
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: directory, Target: directory, ReadOnly: true})
}

func TestWorkingDirectoryKeepsTheDirectoriesOfTheImage(t *testing.T) {
	for _, directory := range []string{"/", "/tmp", "/etc", "/usr", "/opt"} {
		t.Run(directory, func(t *testing.T) {
			source, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			if _, err := os.Stat(directory); err != nil {
				t.Skipf("the host has no %s", directory)
			}

			isolateHost(t)

			options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, directory)

			require.NoError(t, err)
			assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: source, Target: source})

			for _, mount := range options.Mounts {
				assert.NotEqual(t, directory, mount.Target)
			}
		})
	}
}

func TestSourceBelowTheTemporaryDirectoryIsMounted(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	source := t.TempDir()

	resolved, err := filepath.EvalSymlinks(source)
	require.NoError(t, err)

	isolateHost(t)

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, "/tmp")

	require.NoError(t, err)
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: resolved, Target: source})
}

func TestSymlinkedSourceIsMountedAtBothPaths(t *testing.T) {
	source, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(source, link))

	isolateHost(t)

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", link, link)

	require.NoError(t, err)
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: source, Target: source})
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: source, Target: link})
}
