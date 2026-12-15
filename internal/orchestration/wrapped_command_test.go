package orchestration_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/logging"
)

// project returns a reader of these project settings.
func project(settings orchestration.ProjectSettings, err error) func() (orchestration.ProjectSettings, error) {
	return func() (orchestration.ProjectSettings, error) { return settings, err }
}

func TestCommandWithoutAContainerSelectionIsLeftToTheCaller(t *testing.T) {
	installClients(t, "docker", "podman")
	t.Setenv(orchestration.InCLIImageEnv, "")
	t.Setenv(orchestration.ContainerRuntimeEnv, "podman")

	broken := errors.New("broken")

	for name, command := range map[string]orchestration.WrappedCommand{
		"nothing selected":           {},
		"local environment":          {Project: project(orchestration.ProjectSettings{EnvironmentType: "local", PinnedRuntime: "podman"}, nil)},
		"explicit local":             {Runtime: "local", Project: project(orchestration.ProjectSettings{EnvironmentType: "docker"}, nil)},
		"local with broken settings": {Project: project(orchestration.ProjectSettings{EnvironmentType: "local"}, broken)},
		"unreadable settings":        {Project: project(orchestration.ProjectSettings{}, broken)},
	} {
		t.Run(name, func(t *testing.T) {
			ran, err := orchestration.RunInContainer(t.Context(), command)

			require.NoError(t, err)
			assert.False(t, ran)
		})
	}
}

func TestProjectIsNotReadWhenNoContainerIsPossible(t *testing.T) {
	unread := func() (orchestration.ProjectSettings, error) {
		t.Error("project settings were read")

		return orchestration.ProjectSettings{}, nil
	}

	t.Run("explicit local", func(t *testing.T) {
		t.Setenv(orchestration.InCLIImageEnv, "")

		ran, err := orchestration.RunInContainer(t.Context(), orchestration.WrappedCommand{Runtime: "local", Project: unread})

		require.NoError(t, err)
		assert.False(t, ran)
	})

	t.Run("in the CLI image", func(t *testing.T) {
		t.Setenv(orchestration.InCLIImageEnv, "1")

		ran, err := orchestration.RunInContainer(t.Context(), orchestration.WrappedCommand{Runtime: "podman", Project: unread})

		require.NoError(t, err)
		assert.False(t, ran)
	})
}

func TestSeveralEnginesWithoutATerminalRunInDocker(t *testing.T) {
	isolateHost(t)
	installClients(t, "docker", "podman")
	t.Setenv(orchestration.InCLIImageEnv, "")
	t.Setenv(orchestration.ContainerRuntimeEnv, "")

	ctx := system.WithInteraction(t.Context(), false)
	settings := orchestration.ProjectSettings{EnvironmentType: "docker"}
	fake := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })

	var engine string

	ran, err := orchestration.RunInContainerOn(ctx, orchestration.WrappedCommand{Source: t.TempDir(), Project: project(settings, nil)},
		func(name string, _ runtime.ContainerOptions) runtime.Runtime {
			engine = name

			return fake
		})

	require.NoError(t, err)
	assert.True(t, ran)
	assert.Equal(t, orchestration.RuntimeDocker, engine)

	t.Run("broken settings are reported", func(t *testing.T) {
		broken := errors.New("broken")

		_, err := orchestration.RunInContainer(ctx, orchestration.WrappedCommand{Project: project(settings, broken)})

		require.ErrorIs(t, err, broken)
	})
}

func TestContainerWithBrokenSettingsFailsAsAWrappedRun(t *testing.T) {
	t.Setenv(orchestration.InCLIImageEnv, "")

	broken := errors.New("broken")

	ran, err := orchestration.RunInContainer(t.Context(), orchestration.WrappedCommand{Runtime: "podman", Project: project(orchestration.ProjectSettings{}, broken)})

	require.ErrorIs(t, err, broken)
	assert.True(t, ran)
}

func TestUnknownRuntimeIsRejected(t *testing.T) {
	ran, err := orchestration.RunInContainer(t.Context(), orchestration.WrappedCommand{Runtime: "podmn"})

	require.Error(t, err)
	assert.True(t, ran)
}

// unavailableImage is a runtime whose engine has no image for the command.
type unavailableImage struct{}

func (unavailableImage) Start(context.Context, runtime.Command, runtime.Options) (runtime.Process, error) {
	return nil, fmt.Errorf("cannot pull image: %w", docker.ErrImageUnavailable)
}

func TestMissingDevelopmentImageNamesItsBuildTask(t *testing.T) {
	isolateHost(t)
	t.Setenv(orchestration.InCLIImageEnv, "")

	run := func(t *testing.T, engine string) error {
		t.Helper()

		_, err := orchestration.RunInContainerOn(t.Context(), orchestration.WrappedCommand{Source: t.TempDir(), Runtime: engine},
			func(string, runtime.ContainerOptions) runtime.Runtime { return unavailableImage{} })

		require.ErrorIs(t, err, docker.ErrImageUnavailable)

		return err
	}

	setCLIVersion(t, "dev")
	assert.Contains(t, run(t, "docker").Error(), "mise run docker-image")
	assert.Contains(t, run(t, "podman").Error(), "CONTAINER_ENGINE=podman mise run docker-image")

	setCLIVersion(t, "1.2.3")
	assert.NotContains(t, run(t, "podman").Error(), "mise run docker-image")
}

func TestSelectedCommandRunsInTheImageOfItsProjectOnTheSelectedEngine(t *testing.T) {
	isolateHost(t)
	enableTelemetry(t)
	installClients(t, "docker", "podman")
	t.Setenv(orchestration.InCLIImageEnv, "")
	t.Setenv(orchestration.ContainerRuntimeEnv, "")

	for name, tc := range map[string]struct {
		explicit string
		settings orchestration.ProjectSettings
		expected string
	}{
		"flag":   {explicit: "podman", settings: orchestration.ProjectSettings{PHPVersion: "8.4"}, expected: "podman"},
		"pin":    {settings: orchestration.ProjectSettings{EnvironmentType: "docker", PinnedRuntime: "podman", PHPVersion: "8.4"}, expected: "podman"},
		"docker": {explicit: "docker", settings: orchestration.ProjectSettings{PHPVersion: "8.4"}, expected: "docker"},
	} {
		t.Run(name, func(t *testing.T) {
			var (
				engine  string
				options runtime.ContainerOptions
			)

			fake := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{ExitCode: 1} })
			source, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			ran, err := orchestration.RunInContainerOn(t.Context(), orchestration.WrappedCommand{
				Args:    []string{"project", "validate", "--runtime", tc.explicit},
				Source:  source,
				Runtime: tc.explicit,
				Project: project(tc.settings, nil),
			}, func(name string, containerOptions runtime.ContainerOptions) runtime.Runtime {
				engine, options = name, containerOptions

				return fake
			})

			var silent logging.SilenceError

			require.ErrorAs(t, err, &silent)
			assert.True(t, ran)
			assert.Equal(t, tc.expected, engine)
			assert.Equal(t, tc.expected, options.Env[tracking.RuntimeEnv])
			assert.True(t, strings.HasSuffix(options.Image, "-php-8.4"), options.Image)

			var mounted []string
			for _, mount := range options.Mounts {
				mounted = append(mounted, mount.Source)
			}

			assert.Contains(t, mounted, source)

			// The CLI is started through a shell when both streams of the
			// test end in one file.
			started := slices.Concat(fake.Started("shopware-cli"), fake.Started("sh"))
			require.Len(t, started, 1)
			assert.Contains(t, started[0].Args, "validate")
			assert.NotContains(t, started[0].Args, "--runtime")
		})
	}
}

func TestWrappedRunFailsSilentlyAfterTheCLIReported(t *testing.T) {
	require.NoError(t, orchestration.WrappedResult(0))

	var silent logging.SilenceError
	require.ErrorAs(t, orchestration.WrappedResult(1), &silent)

	err := orchestration.WrappedResult(137)
	require.Error(t, err)
	assert.NotErrorAs(t, err, &silent)
}
