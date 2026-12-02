//go:build unix

package extension

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPackageWorkingCopySkipsSpecialFiles(t *testing.T) {
	extDir := writeTestPlugin(t)
	require.NoError(t, syscall.Mkfifo(filepath.Join(extDir, "pipe"), 0o644))
	outputDir := t.TempDir()

	disableGit = true
	t.Cleanup(func() { disableGit = false })

	extensionPackageCmd.SetContext(t.Context())
	require.NoError(t, extensionPackageCmd.Flags().Set("output-directory", outputDir))
	t.Cleanup(func() {
		_ = extensionPackageCmd.Flags().Set("output-directory", "")
	})

	require.NoError(t, extensionPackageCmd.RunE(extensionPackageCmd, []string{extDir}))

	assert.FileExists(t, filepath.Join(outputDir, "FroshTest.zip"))
}
