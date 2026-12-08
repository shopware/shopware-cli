package testhelper

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShellScriptRunsWithEmptyPATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}

	dir := t.TempDir()
	target := filepath.Join(dir, "made")
	scriptPath := filepath.Join(dir, "run")
	// Quote the destination: temp directories may contain spaces or quotes.
	body := CommandPath(t, "mkdir") + " -p " + shellQuote(target) + "\n"
	require.NoError(t, os.WriteFile(scriptPath, []byte(ShellScript(t, body)), 0o755))

	cmd := exec.CommandContext(t.Context(), scriptPath)
	cmd.Env = []string{"PATH="}
	require.NoError(t, cmd.Run())

	info, err := os.Stat(target)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func TestCommandPathQuotesApostrophes(t *testing.T) {
	assert.Equal(t, `'/tmp/it'"'"'s'`, shellQuote("/tmp/it's"))
}

func TestShellScriptShebangAvoidsSpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script")
	}

	realShell := resolveTool(t, "sh")
	spacedDir := filepath.Join(t.TempDir(), "dir with spaces")
	require.NoError(t, os.Mkdir(spacedDir, 0o755))
	require.NoError(t, os.Symlink(realShell, filepath.Join(spacedDir, "sh")))
	t.Setenv("PATH", spacedDir)

	script := ShellScript(t, "printf ok\n")
	line, _, _ := strings.Cut(script, "\n")
	interpreter := strings.TrimPrefix(line, "#!")
	require.NotContains(t, interpreter, " ")
	require.NotContains(t, interpreter, "\t")

	scriptPath := filepath.Join(t.TempDir(), "run")
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o755))
	cmd := exec.CommandContext(t.Context(), scriptPath)
	cmd.Env = []string{"PATH="}
	output, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, "ok", string(output))
}
