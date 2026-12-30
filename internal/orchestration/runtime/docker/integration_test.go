package docker_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
)

// clientScript stands in for the engine client as a real process, so these
// tests cover the Docker runtime on the local runtime without an engine. It
// logs every call, keeps the input of create and answers from files next to it.
// With start.echo its start repeats one line of input on both outputs.
const clientScript = `#!/bin/sh
dir=$(dirname "$0")
printf '%s\n' "$*" >> "$dir/calls.log"

case "$1" in
create)
	cat > "$dir/create.stdin"
	echo 0123456789abcdef
	;;
start)
	if [ -f "$dir/start.echo" ]; then
		read -r line
		printf 'out:%s' "$line"
		printf 'err:%s' "$line" >&2
	fi
	if [ -f "$dir/start.block" ]; then
		echo started
		exec sleep 300
	fi
	if [ -f "$dir/start.exit" ]; then
		exit "$(cat "$dir/start.exit")"
	fi
	;;
inspect)
	cat "$dir/inspect.out"
	;;
esac
`

// scriptedClient is a directory with the client script and its files.
type scriptedClient struct {
	t   *testing.T
	dir string
}

func newScriptedClient(t *testing.T, files map[string]string) scriptedClient {
	t.Helper()

	client := scriptedClient{
		t:   t,
		dir: t.TempDir(),
	}
	require.NoError(t, os.WriteFile(client.binary(), []byte(clientScript), 0o700))
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(client.dir, name), []byte(content), 0o600))
	}

	return client
}

func (c scriptedClient) binary() string {
	return filepath.Join(c.dir, "client")
}

func (c scriptedClient) read(name string) string {
	c.t.Helper()

	content, err := os.ReadFile(filepath.Join(c.dir, name))
	require.NoError(c.t, err)

	return string(content)
}

// removals returns the logged calls that remove a container.
func (c scriptedClient) removals() []string {
	c.t.Helper()

	var removals []string
	for _, call := range strings.Split(strings.TrimSpace(c.read("calls.log")), "\n") {
		if strings.HasPrefix(call, "rm ") {
			removals = append(removals, call)
		}
	}

	return removals
}

func TestClientProcessReceivesEnvironmentOnlyThroughInput(t *testing.T) {
	client := newScriptedClient(t, map[string]string{"inspect.out": "exited|5|\n"})
	containers := docker.New(local.New(), docker.Options{
		Binary: client.binary(),
		Image:  "tools:1",
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	process, err := containers.Start(ctx, runtime.Command{
		Name: "tool",
		Env:  map[string]string{"TOKEN": "secret value"},
	}, runtime.Options{})
	require.NoError(t, err)
	result, err := process.Wait()

	require.NoError(t, err)
	assert.Equal(t, 5, result.ExitCode)
	assert.Equal(t, "TOKEN=secret value\n", client.read("create.stdin"))
	assert.NotContains(t, client.read("calls.log"), "secret value")
	assert.Len(t, client.removals(), 1)
}

func TestClientProcessIsEndedAndContainerRemovedOnCancellation(t *testing.T) {
	client := newScriptedClient(t, map[string]string{"start.block": ""})
	containers := docker.New(local.New(), docker.Options{
		Binary: client.binary(),
		Image:  "tools:1",
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := &lineSignal{
		line: make(chan string, 1),
	}

	process, err := containers.Start(ctx, runtime.Command{
		Name: "tool",
	}, runtime.Options{
		Stdout: started,
	})
	require.NoError(t, err)
	select {
	case <-started.line:
	case <-time.After(time.Minute):
		require.FailNow(t, "the client did not start")
	}
	require.Empty(t, client.removals())

	cancel()
	result, err := process.Wait()

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, -1, result.ExitCode)
	assert.Len(t, client.removals(), 1)
}

func TestClientProcessUsesTheCallersStreams(t *testing.T) {
	client := newScriptedClient(t, map[string]string{"start.echo": "", "inspect.out": "exited|0|\n"})
	containers := docker.New(local.New(), docker.Options{
		Binary: client.binary(),
		Image:  "tools:1",
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var stdout, stderr bytes.Buffer

	process, err := containers.Start(ctx, runtime.Command{
		Name: "tool",
	}, runtime.Options{
		Stdin:  strings.NewReader("input\n"),
		Stdout: &stdout,
		Stderr: &stderr,
	})
	require.NoError(t, err)
	_, err = process.Wait()

	require.NoError(t, err)
	assert.Equal(t, "out:input", stdout.String())
	assert.Equal(t, "err:input", stderr.String())
}

type lineSignal struct {
	buffer bytes.Buffer
	line   chan string
	sent   bool
}

func (s *lineSignal) Write(data []byte) (int, error) {
	s.buffer.Write(data)
	if line, _, complete := strings.Cut(s.buffer.String(), "\n"); complete && !s.sent {
		s.sent = true
		s.line <- strings.TrimSpace(line)
	}

	return len(data), nil
}
