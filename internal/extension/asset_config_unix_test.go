//go:build unix

package extension

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCollectFiles_SkipsSpecialFiles(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "main.js"), nil, 0o644))
	require.NoError(t, syscall.Mkfifo(filepath.Join(src, "pipe"), 0o644))

	var files []string
	require.NoError(t, collectFiles(src, &files, nil))
	assert.ElementsMatch(t, []string{filepath.Join(src, "main.js")}, files)
}
