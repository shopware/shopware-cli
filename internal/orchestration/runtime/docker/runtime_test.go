package docker_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/logging"
)

func TestCommandRunsInOwnContainer(t *testing.T) {
	host := &fakeHost{}
	options := docker.Options{
		Image: "tools:1",
		User:  "1000:1000",
		Mounts: []runtime.ContainerMount{
			{Source: "/home/dev/shop", Target: "/workspace"},
			{Source: "/home/dev/cache", Target: "/cache", ReadOnly: true},
		},
	}
	cmd := runtime.Command{
		Name: "php",
		Args: []string{"bin/console", "argument with spaces", "--entrypoint"},
		Dir:  "/workspace",
		Env:  map[string]string{"TOKEN": "secret value", "APP_ENV": "dev"},
	}

	result, err := run(t, host, options, cmd, runtime.Options{})

	require.NoError(t, err)
	assert.Equal(t, 0, result.ExitCode)

	created := host.called("create")
	require.Len(t, created, 1)
	assert.Equal(t, "docker", created[0].name)
	assert.Equal(t, []string{
		"create", "--pull", "never", "--init", "--label", "com.shopware-cli.role=command",
		"--workdir", "/workspace",
		"--env-file", "/dev/stdin",
		"--user", "1000:1000",
		"--mount", "type=bind,source=/home/dev/shop,target=/workspace",
		"--mount", "type=bind,source=/home/dev/cache,target=/cache,readonly",
		"--entrypoint", "php", "tools:1",
		"bin/console", "argument with spaces", "--entrypoint",
	}, withoutName(t, created[0].args))
	assert.Equal(t, "APP_ENV=dev\nTOKEN=secret value\n", created[0].input)

	started := host.called("start")
	require.Len(t, started, 1)
	assert.Equal(t, []string{"start", "--attach", containerID}, started[0].args)
}

func TestInputKeepsContainerInputOpen(t *testing.T) {
	host := &fakeHost{}

	_, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "cat"}, runtime.Options{Stdin: strings.NewReader("input")})

	require.NoError(t, err)
	assert.Contains(t, host.called("create")[0].args, "--interactive")
	assert.Equal(t, []string{"start", "--attach", "--interactive", containerID}, host.called("start")[0].args)
}

func TestFailedAttachRemovesContainer(t *testing.T) {
	failure := errors.New("cannot start client")
	host := &fakeHost{replies: map[string]reply{"start": {startErr: failure}}}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorIs(t, err, failure)
	assert.Len(t, host.called("rm"), 1)
}

func TestTerminalAllocationIsUnsupported(t *testing.T) {
	host := &fakeHost{}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{TTY: true})

	require.ErrorIs(t, err, runtime.ErrUnsupported)
	assert.Empty(t, host.calls)
}

func TestDebugLoggingOmitsSensitiveData(t *testing.T) {
	core, observed := observer.New(zap.DebugLevel)
	ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())

	const argumentSecret = "argument-secret-not-for-logs"

	const environmentSecret = "environment-secret-not-for-logs"

	host := &fakeHost{replies: map[string]reply{"start": {stdout: "stdout-payload-not-for-logs"}}}
	command := runtime.Command{Name: "tool", Args: []string{argumentSecret}, Env: map[string]string{"TOKEN": environmentSecret}}

	process, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(ctx, command, runtime.Options{Stdout: io.Discard})
	require.NoError(t, err)

	_, err = process.Wait()
	require.NoError(t, err)

	assert.Len(t, observed.FilterField(zap.String("event", "container_started")).All(), 1)
	assert.Len(t, observed.FilterField(zap.String("event", "container_completed")).All(), 1)

	encoded, err := json.Marshal(observed.All())
	require.NoError(t, err)

	for _, secret := range []string{argumentSecret, environmentSecret, "stdout-payload-not-for-logs"} {
		assert.NotContains(t, string(encoded), secret)
	}
}

func TestCancelledCommandStartsNoEngineCall(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	host := &fakeHost{}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(ctx, runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, host.calls)
}

func TestDerivedRuntimeOverridesOnlyWhatItNames(t *testing.T) {
	host := &fakeHost{}
	base := docker.New(host, docker.Options{
		Image:  "php:1",
		User:   "1000:1000",
		Mounts: []runtime.ContainerMount{{Source: "/project", Target: "/project"}},
	})
	derived := base.WithImage("node:1").WithUser("node").WithMounts(runtime.ContainerMount{Source: "/cache", Target: "/cache"})

	for _, target := range []*docker.Runtime{derived, base.WithImage("node:2"), base} {
		process, err := target.Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})
		require.NoError(t, err)

		_, err = process.Wait()
		require.NoError(t, err)
	}

	created := host.called("create")
	require.Len(t, created, 3)
	assert.Equal(t, []string{
		"--user", "node", "--mount", "type=bind,source=/cache,target=/cache", "--entrypoint", "true", "node:1",
	}, created[0].args[len(created[0].args)-7:])
	assert.Equal(t, []string{
		"--user", "1000:1000", "--mount", "type=bind,source=/project,target=/project", "--entrypoint", "true", "node:2",
	}, created[1].args[len(created[1].args)-7:], "what is not named comes from the base")
	assert.Equal(t, []string{
		"--user", "1000:1000", "--mount", "type=bind,source=/project,target=/project", "--entrypoint", "true", "php:1",
	}, created[2].args[len(created[2].args)-7:], "the base stays unchanged")
}
