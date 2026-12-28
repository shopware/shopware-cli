package verifier

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
)

func newTestExecutor() *executor.Executor {
	return executor.New(local.New())
}

// newFakeRuntime returns a runtime that answers the tools from handle and
// knows only the executables the tools start.
func newFakeRuntime(handle func(runtime.Command) runtimetest.Reply) *runtimetest.Runtime {
	fake := runtimetest.New(handle)
	fake.Executables = []string{"composer", "node", "npm", "php"}
	return fake
}

// testExitError returns the error the executor reports for an unsuccessful exit.
func testExitError(t *testing.T, code int) error {
	t.Helper()
	return &runtime.ExitError{
		Code: code,
	}
}

// writeTestFile writes a file a fake tool leaves behind and creates its
// directory. Handlers can run outside the test goroutine, so it does not stop
// the test on failure.
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if assert.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755)) {
		assert.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

// fakeComposerInstall leaves the files a Composer install creates in dir. A
// version is recorded as the installed shopware/core.
func fakeComposerInstall(t *testing.T, dir, version string) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, "vendor/autoload.php"), "")
	if version != "" {
		writeTestFile(t, filepath.Join(dir, "vendor/composer/installed.json"), `{"packages":[{"name":"shopware/core","version":"`+version+`"}]}`)
	}
}

// options returns the values that follow each occurrence of flag in args.
func options(args []string, flag string) []string {
	var values []string
	for index, arg := range args {
		if arg == flag && index+1 < len(args) {
			values = append(values, args[index+1])
		}
	}
	return values
}
