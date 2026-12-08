package testhelper

import (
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

// ShellScript prefixes body with #!/bin/sh. Sandboxes such as Nix provide
// that interpreter. Other tools, including mkdir and sleep, are not at fixed
// paths; embed those with CommandPath.
func ShellScript(tb testing.TB, body string) string {
	tb.Helper()
	return "#!/bin/sh\n" + body
}

// shellQuote returns value as a single POSIX shell word.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}
