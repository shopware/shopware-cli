package orchestration_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/logging"
)

func TestCommandWithoutAContainerSelectionIsLeftToTheCaller(t *testing.T) {
	installClients(t, "docker", "podman")
	t.Setenv(orchestration.InCLIImageEnv, "")
	t.Setenv(orchestration.ContainerRuntimeEnv, "podman")

	for name, command := range map[string]orchestration.WrappedCommand{
		"nothing selected":  {},
		"local environment": {Project: orchestration.ProjectSettings{EnvironmentType: "local", PinnedRuntime: "podman"}},
		"explicit local":    {Runtime: "local", Project: orchestration.ProjectSettings{EnvironmentType: "docker"}},
	} {
		t.Run(name, func(t *testing.T) {
			ran, err := orchestration.RunInContainer(t.Context(), command)

			require.NoError(t, err)
			assert.False(t, ran)
		})
	}
}

func TestCLIInItsImageStartsNoContainer(t *testing.T) {
	t.Setenv(orchestration.InCLIImageEnv, "1")

	ran, err := orchestration.RunInContainer(t.Context(), orchestration.WrappedCommand{Runtime: "podman"})

	require.NoError(t, err)
	assert.False(t, ran)
}

func TestSeveralEnginesWithoutATerminalRunInDocker(t *testing.T) {
	installClients(t, "docker", "podman")
	t.Setenv(orchestration.InCLIImageEnv, "")
	t.Setenv(orchestration.ContainerRuntimeEnv, "")

	ctx := system.WithInteraction(t.Context(), false)

	selected, err := orchestration.SelectWrapped(ctx, orchestration.WrappedCommand{Project: orchestration.ProjectSettings{EnvironmentType: "docker"}})

	require.NoError(t, err)
	assert.Equal(t, orchestration.RuntimeDocker, selected)
}

func TestInvalidPinIsReportedAsAWrappedRun(t *testing.T) {
	t.Setenv(orchestration.InCLIImageEnv, "")
	t.Setenv(orchestration.ContainerRuntimeEnv, "")

	ran, err := orchestration.RunInContainer(t.Context(), orchestration.WrappedCommand{
		Project: orchestration.ProjectSettings{EnvironmentType: "docker", PinnedRuntime: "nerdctl"},
	})

	require.Error(t, err)
	assert.True(t, ran)
}

func TestUnknownRuntimeIsRejected(t *testing.T) {
	ran, err := orchestration.RunInContainer(t.Context(), orchestration.WrappedCommand{Runtime: "podmn"})

	require.Error(t, err)
	assert.True(t, ran)
}

func TestMissingDevelopmentImageNamesItsBuildTask(t *testing.T) {
	missing := fmt.Errorf("cannot pull image: %w", docker.ErrImageUnavailable)

	t.Setenv(orchestration.CLIImageEnv, "")
	setCLIVersion(t, "dev")
	assert.Contains(t, orchestration.WithImageHint(missing, "docker").Error(), "mise run docker-image")
	assert.Contains(t, orchestration.WithImageHint(missing, "podman").Error(), "CONTAINER_ENGINE=podman mise run docker-image")
	require.ErrorIs(t, orchestration.WithImageHint(missing, "podman"), docker.ErrImageUnavailable)

	unreachable := errors.New("cannot reach container engine")
	assert.Equal(t, unreachable, orchestration.WithImageHint(unreachable, "podman"))

	setCLIVersion(t, "1.2.3")
	assert.Equal(t, missing, orchestration.WithImageHint(missing, "podman"))
}

func TestWrappedContainerHasTheImageOfTheProjectAndNamesItsEngine(t *testing.T) {
	isolateHost(t)

	source, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	options, err := orchestration.WrappedContainerOptions(t.Context(), "8.4", source, source, "podman")
	require.NoError(t, err)

	assert.Equal(t, "podman", options.Env[tracking.RuntimeEnv])
	assert.True(t, strings.HasSuffix(options.Image, "-php-8.4"), options.Image)

	var mounted []string
	for _, mount := range options.Mounts {
		mounted = append(mounted, mount.Source)
	}

	assert.Contains(t, mounted, source)
}

func TestWrappedRunFailsSilentlyAfterTheCLIReported(t *testing.T) {
	require.NoError(t, orchestration.WrappedResult(0))

	var silent logging.SilenceError
	require.ErrorAs(t, orchestration.WrappedResult(1), &silent)

	err := orchestration.WrappedResult(137)
	require.Error(t, err)
	assert.NotErrorAs(t, err, &silent)
}
