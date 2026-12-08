package testhelper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// resolveTool returns an absolute path for name. RequireTool skips the test
// locally and fails it in CI when name is not on PATH, so tests never assume
// a fixed location such as /bin/<name>.
func resolveTool(tb testing.TB, name string) string {
	tb.Helper()

	found := RequireTool(tb, name)
	if filepath.IsAbs(found) {
		return found
	}

	absolute, err := filepath.Abs(found)
	require.NoError(tb, err)
	return absolute
}

// CommandPath resolves name and quotes it as one POSIX shell word.
// Resolve it before the test replaces PATH. The absolute path still runs
// after the script can no longer find the tool by name.
func CommandPath(tb testing.TB, name string) string {
	tb.Helper()
	return shellQuote(resolveTool(tb, name))
}

// ShellScript prefixes body with a shebang for sh resolved from PATH.
// The kernel needs an absolute interpreter path and splits that line on
// whitespace, so a shell path containing spaces is exposed through a symlink
// in a directory whose own path has none.
func ShellScript(tb testing.TB, body string) string {
	tb.Helper()
	return "#!" + shebangInterpreter(tb, resolveTool(tb, "sh")) + "\n" + body
}

// shebangInterpreter returns interpreter, or a space-free symlink to it.
func shebangInterpreter(tb testing.TB, interpreter string) string {
	tb.Helper()
	if !strings.ContainsAny(interpreter, " \t") {
		return interpreter
	}

	// testing.TB.TempDir follows TMPDIR, which may itself contain spaces.
	dir, err := os.MkdirTemp(shebangDirParent(), "shopware-cli-sh-") //nolint:usetesting // shebang directory must not contain spaces
	require.NoError(tb, err)
	tb.Cleanup(func() { _ = os.RemoveAll(dir) })
	if strings.ContainsAny(dir, " \t") {
		tb.Fatalf("shebang directory %s contains whitespace", dir)
	}

	link := filepath.Join(dir, "sh")
	require.NoError(tb, os.Symlink(interpreter, link))
	return link
}

// shebangDirParent is a temp directory whose path contains no whitespace.
func shebangDirParent() string {
	if parent := os.TempDir(); !strings.ContainsAny(parent, " \t") {
		return parent
	}
	return "/tmp"
}

// shellQuote returns value as a single POSIX shell word.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}
