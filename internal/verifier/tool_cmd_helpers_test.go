package verifier

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
)

// testRuntime replaces the local runtime of newTestExecutor while a test uses
// useFakeRuntime.
var testRuntime runtime.Runtime

func newTestExecutor() *executor.Executor {
	if testRuntime != nil {
		return executor.New(testRuntime)
	}
	return executor.New(local.New())
}

// testExitError returns the error the executor reports for an unsuccessful exit.
func testExitError(t *testing.T, code int) error {
	t.Helper()
	return &runtime.ExitError{Code: code}
}

// fakeReply is the outcome a test gives a command.
type fakeReply struct {
	Stdout, Stderr string
	ExitCode       int
}

// fakeExecutables are the commands a fake runtime can start, like the tools on
// PATH. Any other name fails to start.
var fakeExecutables = []string{"composer", "node", "npm", "php"}

// fakeRuntime answers commands from a handler without starting a process and
// records them in start order. The handler runs to completion inside Start,
// so tests of cancellation and of a missing executable need the local runtime.
type fakeRuntime struct {
	handle func(runtime.Command) fakeReply

	mu       sync.Mutex
	commands []runtime.Command
}

// useFakeRuntime makes the tools of this test run against handle. The handler
// stands in for the tool, so it may also write the files a tool would write.
func useFakeRuntime(t *testing.T, handle func(runtime.Command) fakeReply) *fakeRuntime {
	t.Helper()
	fake := &fakeRuntime{handle: handle}
	previous := testRuntime
	testRuntime = fake
	t.Cleanup(func() { testRuntime = previous })
	return fake
}

func (r *fakeRuntime) Start(ctx context.Context, command runtime.Command, options runtime.Options) (runtime.Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !slices.Contains(fakeExecutables, command.Name) {
		return nil, fmt.Errorf("cannot start %s: %w", command.Name, exec.ErrNotFound)
	}

	r.mu.Lock()
	r.commands = append(r.commands, command)
	r.mu.Unlock()

	reply := r.handle(command)
	if options.Stdout != nil {
		_, _ = io.WriteString(options.Stdout, reply.Stdout)
	}
	if options.Stderr != nil {
		_, _ = io.WriteString(options.Stderr, reply.Stderr)
	}
	return fakeProcess{exitCode: reply.ExitCode}, nil
}

// started returns the commands started with the given executable name.
func (r *fakeRuntime) started(name string) []runtime.Command {
	r.mu.Lock()
	defer r.mu.Unlock()

	var commands []runtime.Command
	for _, command := range r.commands {
		if command.Name == name {
			commands = append(commands, command)
		}
	}
	return commands
}

// only returns the single command started with the given executable name.
func (r *fakeRuntime) only(t *testing.T, name string) runtime.Command {
	t.Helper()
	commands := r.started(name)
	require.Len(t, commands, 1, "commands started as %s", name)
	return commands[0]
}

type fakeProcess struct{ exitCode int }

func (p fakeProcess) Wait() (runtime.Result, error) {
	return runtime.Result{ExitCode: p.exitCode}, nil
}
func (fakeProcess) Stop(context.Context) error { return nil }
func (fakeProcess) Kill(context.Context) error { return nil }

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
