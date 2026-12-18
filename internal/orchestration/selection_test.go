package orchestration_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration"
)

// installClients makes the machine of a test have exactly these clients.
func installClients(t *testing.T, clients ...string) {
	t.Helper()

	dir := t.TempDir()

	for _, client := range clients {
		if runtime.GOOS == "windows" {
			client += ".exe"
		}

		require.NoError(t, os.WriteFile(filepath.Join(dir, client), []byte("#!/bin/sh\n"), 0o755))
	}

	t.Setenv("PATH", dir)
}

func TestSelectRuntime(t *testing.T) {
	both := []string{"docker", "podman"}

	for name, tc := range map[string]struct {
		explicit, configured, pinned, env string
		clients                           []string
		expected                          string
	}{
		"docker project with only docker":        {configured: "docker", clients: []string{"docker"}, expected: orchestration.RuntimeDocker},
		"docker project with only podman":        {configured: "docker", clients: []string{"podman"}, expected: orchestration.RuntimePodman},
		"docker project without any client":      {configured: "docker", expected: orchestration.RuntimeDocker},
		"config pins the engine":                 {configured: "docker", pinned: "podman", clients: both, expected: orchestration.RuntimePodman},
		"variable wins over the config":          {configured: "docker", pinned: "podman", env: "docker", clients: both, expected: orchestration.RuntimeDocker},
		"flag wins over the variable":            {explicit: "podman", configured: "docker", env: "docker", clients: both, expected: orchestration.RuntimePodman},
		"pin does not need the client":           {configured: "docker", pinned: "podman", clients: []string{"docker"}, expected: orchestration.RuntimePodman},
		"pin selects no container on its own":    {pinned: "podman", env: "podman", clients: both, expected: orchestration.RuntimeLocal},
		"local project":                          {configured: "local", clients: both, expected: orchestration.RuntimeLocal},
		"ssh project":                            {configured: "ssh", clients: both, expected: orchestration.RuntimeLocal},
		"nothing configured":                     {clients: both, expected: orchestration.RuntimeLocal},
		"explicit docker without configuration":  {explicit: "docker", clients: both, expected: orchestration.RuntimeDocker},
		"explicit docker stays with only podman": {explicit: "docker", clients: []string{"podman"}, expected: orchestration.RuntimeDocker},
		"explicit podman without configuration":  {explicit: "podman", clients: both, expected: orchestration.RuntimePodman},
		"explicit local wins over docker":        {explicit: "local", configured: "docker", pinned: "podman", clients: both, expected: orchestration.RuntimeLocal},
		"explicit docker wins over local":        {explicit: "docker", configured: "local", clients: both, expected: orchestration.RuntimeDocker},
	} {
		t.Run(name, func(t *testing.T) {
			installClients(t, tc.clients...)
			t.Setenv(orchestration.ContainerRuntimeEnv, tc.env)

			selected, err := orchestration.SelectRuntime(tc.explicit, tc.configured, tc.pinned)

			require.NoError(t, err)
			assert.Equal(t, tc.expected, selected)
		})
	}
}

func TestSelectRuntimeLeavesSeveralEnginesToTheUser(t *testing.T) {
	installClients(t, "docker", "podman")
	t.Setenv(orchestration.ContainerRuntimeEnv, "")

	_, err := orchestration.SelectRuntime("", "docker", "")

	var undecided *orchestration.UndecidedRuntimeError

	require.ErrorAs(t, err, &undecided)
	assert.Equal(t, []string{"docker", "podman"}, undecided.Installed)
}

func TestSelectRuntimeRejectsAnUnknownPin(t *testing.T) {
	installClients(t, "docker")

	t.Run("project config", func(t *testing.T) {
		t.Setenv(orchestration.ContainerRuntimeEnv, "")

		_, err := orchestration.SelectRuntime("", "docker", "apple")

		require.Error(t, err)
	})

	t.Run("variable", func(t *testing.T) {
		t.Setenv(orchestration.ContainerRuntimeEnv, "local")

		_, err := orchestration.SelectRuntime("", "docker", "")

		require.Error(t, err)
	})
}

func TestValidateRuntime(t *testing.T) {
	assert.NoError(t, orchestration.ValidateRuntime(""))
	assert.NoError(t, orchestration.ValidateRuntime("docker"))
	assert.NoError(t, orchestration.ValidateRuntime("podman"))
	assert.Error(t, orchestration.ValidateRuntime("containerd"))
}
