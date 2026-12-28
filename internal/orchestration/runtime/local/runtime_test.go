package local_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
	"github.com/shopware/shopware-cli/logging"
)

// inspection records values observed by the real child process.
type inspection struct {
	Args                                 []string
	Dir, PWD, Inherited, Override, Empty string
	EmptySet                             bool
}

// TestLocalHelperProcess supplies a real subprocess for runtime tests.
func TestLocalHelperProcess(t *testing.T) {
	if os.Getenv("LOCAL_RUNTIME_HELPER") != "1" {
		return
	}

	separator := slices.Index(os.Args, "--")
	if separator < 0 || separator+1 >= len(os.Args) {
		fmt.Fprintln(os.Stderr, "missing helper mode")
		os.Exit(2)
	}

	args := os.Args[separator+1:]
	fail := func(err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}

	switch args[0] {
	case "inspect":
		dir, err := os.Getwd()
		fail(err)
		empty, emptySet := os.LookupEnv("LOCAL_EMPTY")
		fail(json.NewEncoder(os.Stdout).Encode(inspection{
			Args:      args[1:],
			Dir:       dir,
			PWD:       os.Getenv("PWD"),
			Inherited: os.Getenv("LOCAL_INHERITED"),
			Override:  os.Getenv("LOCAL_OVERRIDE"),
			Empty:     empty,
			EmptySet:  emptySet,
		}))
	case "streams", "streams-exit":
		_, err := io.WriteString(os.Stdout, "stdout")
		fail(err)
		_, err = io.WriteString(os.Stderr, "stderr")
		fail(err)
		if args[0] == "streams-exit" {
			os.Exit(7)
		}
	case "payloads":
		_, err := io.WriteString(os.Stdout, "stdout-payload-not-for-logs")
		fail(err)
		_, err = io.WriteString(os.Stderr, "stderr-payload-not-for-logs")
		fail(err)
		os.Exit(7)
	case "chatty-exit":
		// Keep writing after the reader went away, as a verbose tool would.
		signal.Ignore(syscall.SIGPIPE)
		chunk := bytes.Repeat([]byte("o"), 32*1024)
		for range 32 {
			_, _ = os.Stdout.Write(chunk)
		}
		os.Exit(7)
	case "exit":
		_, err := io.WriteString(os.Stdout, "before exit")
		fail(err)
		os.Exit(7)
	case "copy":
		_, err := io.Copy(os.Stdout, os.Stdin)
		fail(err)
	default:
		fmt.Fprintln(os.Stderr, "unknown helper mode:", args[0])
		os.Exit(2)
	}
	os.Exit(0)
}

func helper(t *testing.T, mode string, args ...string) runtime.Command {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	helperArgs := append([]string{"-test.run=^TestLocalHelperProcess$", "--", mode}, args...)

	return runtime.Command{
		Name: executable,
		Args: helperArgs,
		Env:  map[string]string{"LOCAL_RUNTIME_HELPER": "1", "GORACE": "atexit_sleep_ms=0"},
	}
}

// runHelper runs cmd to its end and returns what it wrote to stdout.
func runHelper(t *testing.T, cmd runtime.Command, input io.Reader) (string, runtime.Result, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var output bytes.Buffer
	process, err := local.New().Start(ctx, cmd, runtime.Options{
		Stdin:  input,
		Stdout: &output,
	})
	if err != nil {
		return "", runtime.Result{}, err
	}

	result, err := process.Wait()
	return output.String(), result, err
}

func TestCommandArgumentsDirectoryAndEnvironment(t *testing.T) {
	t.Setenv("LOCAL_INHERITED", "inherited")
	t.Setenv("LOCAL_OVERRIDE", "parent")
	t.Setenv("LOCAL_EMPTY", "parent")

	dir := t.TempDir()
	args := []string{"space here", "$(not-a-shell);*", ""}
	cmd := helper(t, "inspect", args...)
	cmd.Dir = dir
	cmd.Env["LOCAL_OVERRIDE"] = "child"
	cmd.Env["LOCAL_EMPTY"] = ""

	inspect := func(cmd runtime.Command) inspection {
		output, _, err := runHelper(t, cmd, nil)
		require.NoError(t, err)

		var got inspection
		require.NoError(t, json.Unmarshal([]byte(output), &got))
		return got
	}

	got := inspect(cmd)
	assert.Equal(t, args, got.Args)

	resolvedDir, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	resolvedGot, err := filepath.EvalSymlinks(got.Dir)
	require.NoError(t, err)
	assert.Equal(t, resolvedDir, resolvedGot)

	assert.Equal(t, dir, got.PWD)
	assert.Equal(t, "inherited", got.Inherited)
	assert.Equal(t, "child", got.Override)
	assert.Empty(t, got.Empty)
	assert.True(t, got.EmptySet, "an empty override must remain present in the child environment")

	cmd.Env["PWD"] = "explicit pwd"
	assert.Equal(t, "explicit pwd", inspect(cmd).PWD, "an explicit PWD wins over the directory")
}

func TestInputForwarding(t *testing.T) {
	devNull, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { _ = devNull.Close() })

	for _, tc := range []struct {
		name  string
		input io.Reader
		want  string
	}{
		{
			name:  "nil input",
			input: nil,
			want:  "",
		},
		{
			name:  "reader input",
			input: strings.NewReader("input data"),
			want:  "input data",
		},
		{
			name:  "null device",
			input: devNull,
			want:  "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output, result, err := runHelper(t, helper(t, "copy"), tc.input)
			require.NoError(t, err)

			assert.Equal(t, 0, result.ExitCode)
			assert.Equal(t, tc.want, output)
		})
	}
}

func TestTerminalIsRejected(t *testing.T) {
	local.SetTerminalDetection(t, func(*os.File) bool { return true })

	input, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { _ = input.Close() })

	for _, tc := range []struct {
		name    string
		options runtime.Options
	}{
		{
			name: "terminal input",
			options: runtime.Options{
				Stdin: input,
			},
		},
		{
			name: "terminal allocation",
			options: runtime.Options{
				TTY: true,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			process, err := local.New().Start(t.Context(), helper(t, "copy"), tc.options)

			assert.Nil(t, process)
			assert.ErrorIs(t, err, runtime.ErrUnsupported)
		})
	}
}

func TestStartFailures(t *testing.T) {
	ctx := t.Context()
	missing := runtime.Command{
		Name: "local-runtime-definitely-missing-executable",
	}
	invalidDir := helper(t, "streams")
	invalidDir.Dir = filepath.Join(t.TempDir(), "missing")
	for _, tt := range []struct {
		name     string
		canceled bool
		command  runtime.Command
		cause    error
	}{
		{
			name:    "missing executable",
			command: missing,
			cause:   exec.ErrNotFound,
		},
		{
			name:    "missing working directory",
			command: invalidDir,
			cause:   os.ErrNotExist,
		},
		{
			name:     "canceled context",
			canceled: true,
			command:  helper(t, "streams"),
			cause:    context.Canceled,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()

			if tt.canceled {
				cancel()
			}

			process, err := local.New().Start(ctx, tt.command, runtime.Options{})

			assert.Nil(t, process)
			assert.ErrorIs(t, err, tt.cause)
		})
	}
}

func TestExitAndRepeatedConcurrentWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	process, err := local.New().Start(ctx, helper(t, "exit"), runtime.Options{})
	require.NoError(t, err)

	const count = 4
	results := make([]runtime.Result, count)
	errs := make([]error, count)
	var wg sync.WaitGroup

	for i := range count {
		wg.Go(func() { results[i], errs[i] = process.Wait() })
	}
	wg.Wait()

	for i := range count {
		require.NoError(t, errs[i])
		assert.Equal(t, 7, results[i].ExitCode)
		require.NotNil(t, results[i].Usage)
	}

	results[0].Usage.CPUTime++
	assert.NotEqual(t, results[0].Usage.CPUTime, results[1].Usage.CPUTime, "every Wait call gets its own resource usage")

	cancel()
	again, err := process.Wait()
	require.NoError(t, err)
	assert.Equal(t, 7, again.ExitCode, "cancellation after completion must not change the result")
}

// failingWriter simulates both explicit and short output writes.
type failingWriter struct {
	err   error
	short bool
}

func (w failingWriter) Write(p []byte) (int, error) {
	if w.short {
		return 0, nil
	}
	return 0, w.err
}

func TestOutputFailuresKeepExitCode(t *testing.T) {
	failure := errors.New("stdout unavailable")

	for _, tc := range []struct {
		name   string
		mode   string
		stdout io.Writer
		cause  error
	}{
		{
			name: "write error",
			mode: "streams-exit",
			stdout: failingWriter{
				err: failure,
			},
			cause: failure,
		},
		{
			name: "short write",
			mode: "streams-exit",
			stdout: failingWriter{
				short: true,
			},
			cause: io.ErrShortWrite,
		},
		// The command must see a closed pipe instead of blocking on a full one.
		{
			name: "command keeps writing",
			mode: "chatty-exit",
			stdout: failingWriter{
				err: failure,
			},
			cause: failure,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			process, err := local.New().Start(ctx, helper(t, tc.mode), runtime.Options{
				Stdout: tc.stdout,
			})
			require.NoError(t, err)

			result, err := process.Wait()
			assert.Equal(t, 7, result.ExitCode)
			assert.ErrorIs(t, err, tc.cause)
		})
	}
}

// TestFileStreamsRemainOwnedByCaller checks that the child gets the caller's
// files themselves, not pipes in between, and that none of them is closed.
func TestFileStreamsRemainOwnedByCaller(t *testing.T) {
	dir := t.TempDir()
	input, err := os.CreateTemp(dir, "input")
	require.NoError(t, err)
	t.Cleanup(func() { _ = input.Close() })
	_, err = input.WriteString("file input")
	require.NoError(t, err)
	_, err = input.Seek(0, io.SeekStart)
	require.NoError(t, err)

	output, err := os.CreateTemp(dir, "output")
	require.NoError(t, err)
	t.Cleanup(func() { _ = output.Close() })
	stderr, err := os.CreateTemp(dir, "stderr")
	require.NoError(t, err)
	t.Cleanup(func() { _ = stderr.Close() })

	script := "if [ -f /dev/stdout ]; then printf 'regular '; fi; cat"
	command := runtime.Command{
		Name: "sh",
		Args: []string{"-c", script},
	}
	process, err := local.New().Start(t.Context(), command, runtime.Options{
		Stdin:  input,
		Stdout: output,
		Stderr: stderr,
	})
	require.NoError(t, err)

	result, err := process.Wait()
	require.NoError(t, err)
	assert.Equal(t, 0, result.ExitCode)

	data, err := os.ReadFile(output.Name())
	require.NoError(t, err)
	assert.Equal(t, "regular file input", string(data))

	for _, file := range []*os.File{input, output, stderr} {
		_, err = file.Seek(0, io.SeekStart)
		assert.NoError(t, err, "the runtime closed %s", file.Name())
	}
}

func TestLocalDebugLoggingOmitsSensitiveData(t *testing.T) {
	core, observed := observer.New(zap.DebugLevel)
	ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())
	const argumentSecret = "argument-secret-not-for-logs"
	const environmentSecret = "environment-secret-not-for-logs"
	failure := errors.New("sensitive stream payload")
	cmd := helper(t, "payloads", argumentSecret)
	cmd.Env["LOCAL_LOGGING_SECRET"] = environmentSecret

	process, err := local.New().Start(ctx, cmd, runtime.Options{
		Stdout: failingWriter{
			err: failure,
		},
	})
	require.NoError(t, err)

	result, err := process.Wait()
	require.ErrorIs(t, err, failure)
	assert.Equal(t, 7, result.ExitCode)

	_, _ = process.Wait()

	started := observed.FilterField(zap.String("event", "process_started")).All()
	completed := observed.FilterField(zap.String("event", "process_completed")).All()
	require.Len(t, started, 1)
	require.Len(t, completed, 1, "completion belongs to the process, not each Wait call")

	encoded, err := json.Marshal(observed.All())
	require.NoError(t, err)
	secrets := []string{
		argumentSecret, environmentSecret, "stdout-payload-not-for-logs", "stderr-payload-not-for-logs", failure.Error(),
	}
	for _, secret := range secrets {
		assert.NotContains(t, string(encoded), secret)
	}
}
