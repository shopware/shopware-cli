//go:build unix

package system

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopyFilesSkipsNamedPipe(t *testing.T) {
	t.Parallel()
	src, dst := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "file"), []byte("content"), 0o644))
	require.NoError(t, syscall.Mkfifo(filepath.Join(src, "pipe"), 0o644))

	require.NoError(t, CopyFiles(t.Context(), src, dst))

	assert.FileExists(t, filepath.Join(dst, "file"))
	_, err := os.Lstat(filepath.Join(dst, "pipe"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}
