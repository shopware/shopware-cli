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

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, source, nil)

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

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, directory, nil)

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

			options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, directory, nil)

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

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, "/tmp", nil)

	require.NoError(t, err)
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: resolved, Target: source})
}

func TestSymlinkedSourceIsMountedAtBothPaths(t *testing.T) {
	source, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(source, link))

	isolateHost(t)

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", link, link, nil)

	require.NoError(t, err)
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: source, Target: source})
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: source, Target: link})
}

func TestAdditionalPathsAreMountedWritable(t *testing.T) {
	source, additional := t.TempDir(), t.TempDir()

	resolved, err := filepath.EvalSymlinks(additional)
	require.NoError(t, err)

	directory := filepath.Join(resolved, "below")
	require.NoError(t, os.Mkdir(directory, 0o755))

	isolateHost(t)

	options, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, directory, []string{additional})

	require.NoError(t, err)
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: resolved, Target: additional})
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: resolved, Target: resolved})
	assert.Contains(t, options.Mounts, runtime.ContainerMount{Source: directory, Target: directory})
}

func TestUnusableAdditionalPathsAreRejected(t *testing.T) {
	source, home := t.TempDir(), t.TempDir()

	isolateHost(t)
	t.Setenv("HOME", home)

	for name, path := range map[string]string{
		"missing":                  filepath.Join(home, "missing"),
		"home directory":           home,
		"parent of home directory": filepath.Dir(home),
		"root":                     "/",
		"directory of the image":   "/etc",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := orchestration.WorkspaceContainerOptions(t.Context(), "", source, source, []string{path})

			var problem *orchestration.AdditionalMountError
			require.ErrorAs(t, err, &problem)
			assert.Equal(t, path, problem.Path)
		})
	}
}

func TestStartDirectoryContainsTheSourceAndAllPaths(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	source := filepath.Join(project, "custom", "plugins", "Demo")
	require.NoError(t, os.MkdirAll(source, 0o755))

	for name, tc := range map[string]struct {
		paths    []string
		expected string
	}{
		"nothing outside":  {paths: []string{filepath.Join(source, "src")}, expected: source},
		"sibling":          {paths: []string{filepath.Join(project, "custom", "plugins", "Other")}, expected: filepath.Join(project, "custom", "plugins")},
		"different depths": {paths: []string{filepath.Join(project, "vendor"), filepath.Join(project, "custom", "apps")}, expected: project},
	} {
		t.Run(name, func(t *testing.T) {
			directory, ok := orchestration.StartDirectory(source, tc.paths)

			assert.True(t, ok)
			assert.Equal(t, tc.expected, directory)
		})
	}
}

func TestStartDirectoryIsRefusedWhenItCannotBeMounted(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", home)

	source := filepath.Join(home, "Demo")
	require.NoError(t, os.Mkdir(source, 0o755))

	for name, path := range map[string]string{
		"home directory": filepath.Join(home, "Other"),
		"root":           "/unrelated",
	} {
		t.Run(name, func(t *testing.T) {
			_, ok := orchestration.StartDirectory(source, []string{path})

			assert.False(t, ok)
		})
	}
}

func TestStartDirectoryFollowsLinks(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	outside, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	plugins := filepath.Join(project, "custom", "plugins")
	source := filepath.Join(plugins, "Demo")
	linkedSource := filepath.Join(plugins, "Linked")
	linkedPackage := filepath.Join(project, "vendor", "acme")

	require.NoError(t, os.MkdirAll(source, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(plugins, "Other"), 0o755))
	require.NoError(t, os.Mkdir(filepath.Dir(linkedPackage), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(plugins, "Other"), linkedPackage))
	require.NoError(t, os.Symlink(outside, linkedSource))

	for name, tc := range map[string]struct {
		source string
		paths  []string
	}{
		"package that Composer linked": {source: source, paths: []string{linkedPackage}},
		"symlinked source":             {source: linkedSource, paths: []string{filepath.Join(project, "vendor"), linkedSource}},
	} {
		t.Run(name, func(t *testing.T) {
			directory, ok := orchestration.StartDirectory(tc.source, tc.paths)

			assert.True(t, ok)
			assert.Equal(t, project, directory)
		})
	}
}
