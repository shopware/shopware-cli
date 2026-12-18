package docker_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
)

func TestMinimalCommandAddsNoOptionalSettings(t *testing.T) {
	host := &fakeHost{}

	process, err := docker.New(host, docker.Options{Binary: "podman", Image: "tools:1"}).
		Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})
	require.NoError(t, err)

	_, err = process.Wait()

	require.NoError(t, err)
	created := host.called("create")
	require.Len(t, created, 1)
	assert.Equal(t, "podman", created[0].name)
	assert.Equal(t, []string{"create", "--pull", "never", "--init", "--security-opt", "no-new-privileges", "--label", "com.shopware-cli.role=command", "tools:1", "true"}, withoutName(t, created[0].args))
	assert.Empty(t, created[0].input)
}

func TestCommandGoesToTheEntrypointOfTheImageByDefault(t *testing.T) {
	host := &fakeHost{}

	process, err := docker.New(host, docker.Options{Image: "tools:1"}).
		Start(t.Context(), runtime.Command{Name: "php", Args: []string{"-v"}}, runtime.Options{})
	require.NoError(t, err)

	_, err = process.Wait()
	require.NoError(t, err)

	created := host.called("create")
	require.Len(t, created, 1)
	assert.NotContains(t, created[0].args, "--entrypoint")
	assert.Equal(t, []string{"tools:1", "php", "-v"}, created[0].args[len(created[0].args)-3:])
}

func TestConfiguredEntrypointStartsTheCommand(t *testing.T) {
	host := &fakeHost{}
	options := docker.Options{Image: "tools:1", Entrypoint: []string{"/entrypoint", "/prepare.sh"}}

	process, err := docker.New(host, options).
		Start(t.Context(), runtime.Command{Name: "php", Args: []string{"-v"}}, runtime.Options{})
	require.NoError(t, err)

	_, err = process.Wait()
	require.NoError(t, err)

	created := host.called("create")
	require.Len(t, created, 1)
	assert.Equal(t, []string{"--entrypoint", "/entrypoint", "tools:1", "/prepare.sh", "php", "-v"}, created[0].args[len(created[0].args)-6:])
}

func TestEngineOptionsOfTheRuntimeReachEveryContainer(t *testing.T) {
	for name, tc := range map[string]struct {
		user     string
		expected []string
	}{
		"image user": {expected: []string{"--security-opt", "label=disable"}},
		"own user":   {user: "1000:1000", expected: []string{"--user", "1000:1000", "--userns", "keep-id", "--security-opt", "label=disable"}},
		"root":       {user: "0:0", expected: []string{"--user", "0:0", "--security-opt", "label=disable"}},
	} {
		t.Run(name, func(t *testing.T) {
			host := &fakeHost{}
			options := docker.Options{Image: "tools:1", User: tc.user, UserNamespace: "keep-id", SecurityOptions: []string{"label=disable"}}

			_, err := run(t, host, options, runtime.Command{Name: "true"}, runtime.Options{})

			require.NoError(t, err)

			args := withoutName(t, host.called("create")[0].args)
			assert.Equal(t, slices.Concat(
				[]string{"create", "--pull", "never", "--init", "--security-opt", "no-new-privileges", "--label", "com.shopware-cli.role=command"},
				tc.expected,
				[]string{"tools:1", "true"},
			), args)
		})
	}
}

func TestMountPathWithCommaStaysOneField(t *testing.T) {
	host := &fakeHost{}
	options := docker.Options{Image: "tools:1", Mounts: []runtime.ContainerMount{{Source: "/home/a,b", Target: "/workspace"}}}

	_, err := run(t, host, options, runtime.Command{Name: "true"}, runtime.Options{})

	require.NoError(t, err)
	assert.Contains(t, host.called("create")[0].args, `type=bind,"source=/home/a,b",target=/workspace`)
}

func TestNamedVolumeIsMountedByName(t *testing.T) {
	host := &fakeHost{}
	options := docker.Options{Image: "tools:1", Mounts: []runtime.ContainerMount{
		{Type: runtime.MountVolume, Source: "tool-cache", Target: "/tools", ReadOnly: true},
	}}

	_, err := run(t, host, options, runtime.Command{Name: "true"}, runtime.Options{})

	require.NoError(t, err)
	assert.Contains(t, host.called("create")[0].args, "type=volume,source=tool-cache,target=/tools,readonly")
}

func TestEnvironmentThatTheEnvFileCannotHoldIsRejected(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"line break in value": {"TOKEN": "first\nsecond"},
		"equals in name":      {"A=B": "second"},
		"empty name":          {"": "second"},
		"space around name":   {" TOKEN": "second"},
		"space in name":       {"TO KEN": "second"},
		"null byte in value":  {"TOKEN": "second\x00"},
		"invalid text":        {"TOKEN": "second\xff"},
		"comment as name":     {"#TOKEN": "second"},
		"byte order mark":     {"\ufeff": "second"},
		"value beyond limit":  {"TOKEN": strings.Repeat("second", 64*1024/len("second"))},
	} {
		t.Run(name, func(t *testing.T) {
			host := &fakeHost{}

			_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true", Env: env}, runtime.Options{})

			require.Error(t, err)
			assert.NotContains(t, err.Error(), "second", "values can be credentials")
			assert.Empty(t, host.calls)
		})
	}
}

func TestConfiguredEnvironmentReachesEveryCommand(t *testing.T) {
	host := &fakeHost{}
	options := docker.Options{Image: "tools:1", Env: map[string]string{"HOME": "/home/tools", "APP_ENV": "prod"}}

	process, err := docker.New(host, options).
		Start(t.Context(), runtime.Command{Name: "php", Env: map[string]string{"APP_ENV": "dev"}}, runtime.Options{})
	require.NoError(t, err)

	_, err = process.Wait()
	require.NoError(t, err)

	created := host.called("create")
	require.Len(t, created, 1)
	assert.Contains(t, created[0].input, "HOME=/home/tools\n")
	assert.Contains(t, created[0].input, "APP_ENV=dev\n", "the command's own value wins")
	assert.NotContains(t, created[0].input, "APP_ENV=prod")
}
