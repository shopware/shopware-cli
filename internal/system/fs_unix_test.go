//go:build unix

package system

import (
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyDirectorySetgid(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, restoreDirectoryMode(dir, 0o750|os.ModeSetgid))

	// Simulate a filesystem that accepted chmod but dropped setgid.
	require.NoError(t, os.Chmod(dir, 0o750))
	err := verifyDirectorySetgid(dir)
	require.ErrorContains(t, err, "setgid")
	assert.ErrorContains(t, err, dir)

	err = verifyDirectorySetgid(filepath.Join(dir, "missing"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestCopyFilesNamedPipe(t *testing.T) {
	t.Parallel()
	src, dst := t.TempDir(), t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(src, "pipe"), 0o644))

	err := CopyFiles(t.Context(), src, dst)
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(dst, "pipe"))
}

func TestCopySocket(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	t.Chdir(src)
	socket, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", "s")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, socket.Close()) })
	for _, name := range []string{"keep", ".git", "exclude"} {
		require.NoError(t, os.WriteFile(filepath.Join(src, name), []byte("file"), 0o600))
	}
	require.NoError(t, os.Symlink("keep", filepath.Join(src, "link")))
	require.NoError(t, CopyFilesWithOptions(t.Context(), src, dst, CopyOptions{
		Exclude:      func(path string) bool { return path == "exclude" },
		SkipSymlinks: true,
	}))
	files, err := os.ReadDir(dst)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "keep", files[0].Name())
}
