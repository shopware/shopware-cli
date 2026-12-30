package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBugReport(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROJECT_ROOT", dir)
	t.Setenv("PHP_BINARY", filepath.Join(dir, "missing"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "composer.lock"), []byte(`{"packages":[{"name":"shopware/core","version":"v6.6.1.0"}]}`), 0o600))
	cmd, _, err := rootCmd.Find([]string{"bug-report"})
	require.NoError(t, err)
	var out bytes.Buffer
	cmd.SetOut(&out)
	prev := cmd.Context()
	cmd.SetContext(t.Context())
	t.Cleanup(func() { cmd.SetOut(nil); cmd.SetContext(prev) })
	require.NoError(t, bugReport(cmd, []string{"extension", "package", dir, "--token=private-value"}))
	assert.Contains(t, out.String(), "Shopware Version: 6.6.1.0\n")
	assert.Contains(t, out.String(), "CLI Command: shopware-cli extension package\n")
	assert.NotContains(t, out.String(), dir)
	assert.NotContains(t, out.String(), "private-value")
	out.Reset()
	require.Error(t, bugReport(cmd, []string{"private-value"}))
	assert.Empty(t, out.String())
}

func TestReportVersion(t *testing.T) {
	assert.Equal(t, "8.4.3", reportVersion("8.4.3"))
	assert.Equal(t, "unknown", reportVersion("8.4.3\n/private/path"))
	assert.Equal(t, "unknown", reportVersion("dev-private-branch"))
}
