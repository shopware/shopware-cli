package orchestration_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/logging"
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

// outsideCI makes a test run as on a developer machine, also in a pipeline.
func outsideCI(t *testing.T) {
	t.Helper()

	for _, name := range system.CIEnvVars {
		t.Setenv(name, "")
	}
}

func TestSelectRuntime(t *testing.T) {
	both := []string{"docker", "podman"}

	for name, tc := range map[string]struct {
		explicit, configured, pinned, env string
		ci                                bool
		clients                           []string
		expected                          string
	}{
		"CI runs a docker project locally":        {configured: "docker", ci: true, clients: both, expected: orchestration.RuntimeLocal},
		"CI ignores the pin of the config":        {configured: "docker", pinned: "podman", ci: true, clients: both, expected: orchestration.RuntimeLocal},
		"CI follows the variable":                 {configured: "docker", env: "podman", ci: true, clients: both, expected: orchestration.RuntimePodman},
		"CI follows the flag":                     {explicit: "docker", configured: "docker", ci: true, clients: both, expected: orchestration.RuntimeDocker},
		"docker project with only docker":         {configured: "docker", clients: []string{"docker"}, expected: orchestration.RuntimeDocker},
		"docker project with only podman":         {configured: "docker", clients: []string{"podman"}, expected: orchestration.RuntimePodman},
		"docker project without any client":       {configured: "docker", expected: orchestration.RuntimeDocker},
		"docker project with both prefers docker": {configured: "docker", clients: both, expected: orchestration.RuntimeDocker},
		"config pins the engine":                  {configured: "docker", pinned: "podman", clients: both, expected: orchestration.RuntimePodman},
		"variable wins over the config":           {configured: "docker", pinned: "podman", env: "docker", clients: both, expected: orchestration.RuntimeDocker},
		"flag wins over the variable":             {explicit: "podman", configured: "docker", env: "docker", clients: both, expected: orchestration.RuntimePodman},
		"pin does not need the client":            {configured: "docker", pinned: "podman", clients: []string{"docker"}, expected: orchestration.RuntimePodman},
		"pin selects no container on its own":     {pinned: "podman", env: "podman", clients: both, expected: orchestration.RuntimeLocal},
		"local project":                           {configured: "local", clients: both, expected: orchestration.RuntimeLocal},
		"ssh project":                             {configured: "ssh", clients: both, expected: orchestration.RuntimeLocal},
		"nothing configured":                      {clients: both, expected: orchestration.RuntimeLocal},
		"explicit docker without configuration":   {explicit: "docker", clients: both, expected: orchestration.RuntimeDocker},
		"explicit docker stays with only podman":  {explicit: "docker", clients: []string{"podman"}, expected: orchestration.RuntimeDocker},
		"explicit podman without configuration":   {explicit: "podman", clients: both, expected: orchestration.RuntimePodman},
		"explicit local wins over docker":         {explicit: "local", configured: "docker", pinned: "podman", clients: both, expected: orchestration.RuntimeLocal},
		"explicit docker wins over local":         {explicit: "docker", configured: "local", clients: both, expected: orchestration.RuntimeDocker},
	} {
		t.Run(name, func(t *testing.T) {
			installClients(t, tc.clients...)
			outsideCI(t)
			t.Setenv(orchestration.ContainerRuntimeEnv, tc.env)

			if tc.ci {
				t.Setenv("CI", "true")
			}

			selected, err := orchestration.SelectRuntime(t.Context(), tc.explicit, tc.configured, tc.pinned)

			require.NoError(t, err)
			assert.Equal(t, tc.expected, selected)
		})
	}
}

func TestSelectRuntimeLogsTheDecisionForVerbose(t *testing.T) {
	for name, tc := range map[string]struct {
		explicit, configured, pinned, env string
		ci                                bool
		clients                           []string
		expected                          string
	}{
		"CI":              {configured: "docker", ci: true, expected: "Selected the local runtime (CI environment, select a container with --runtime or SHOPWARE_CLI_CONTAINER_RUNTIME)"},
		"flag":            {explicit: "podman", expected: "Selected the podman runtime (--runtime)"},
		"environment":     {configured: "local", expected: "Selected the local runtime (the environment is not of type docker)"},
		"variable":        {configured: "docker", env: "podman", expected: "Selected the podman runtime (SHOPWARE_CLI_CONTAINER_RUNTIME)"},
		"project config":  {configured: "docker", pinned: "podman", expected: `Selected the podman runtime ("container.runtime" in the project config)`},
		"installed":       {configured: "docker", clients: []string{"podman"}, expected: "Selected the podman runtime (first installed engine of docker, podman)"},
		"nothing to find": {configured: "docker", expected: "Selected the docker runtime (no container engine is installed)"},
	} {
		t.Run(name, func(t *testing.T) {
			installClients(t, tc.clients...)
			outsideCI(t)
			t.Setenv(orchestration.ContainerRuntimeEnv, tc.env)

			if tc.ci {
				t.Setenv("CI", "true")
			}

			core, logs := observer.New(zap.DebugLevel)
			ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())

			_, err := orchestration.SelectRuntime(ctx, tc.explicit, tc.configured, tc.pinned)

			require.NoError(t, err)
			require.Equal(t, 1, logs.Len())
			assert.Equal(t, zap.DebugLevel, logs.All()[0].Level)
			assert.Equal(t, tc.expected, logs.All()[0].Message)
		})
	}
}

func TestSelectRuntimeRejectsAnUnknownPin(t *testing.T) {
	installClients(t, "docker")
	outsideCI(t)

	t.Run("project config", func(t *testing.T) {
		t.Setenv(orchestration.ContainerRuntimeEnv, "")

		_, err := orchestration.SelectRuntime(t.Context(), "", "docker", "apple")

		require.Error(t, err)
	})

	t.Run("variable", func(t *testing.T) {
		t.Setenv(orchestration.ContainerRuntimeEnv, "local")

		_, err := orchestration.SelectRuntime(t.Context(), "", "docker", "")

		require.Error(t, err)
	})
}

func TestValidateRuntime(t *testing.T) {
	assert.NoError(t, orchestration.ValidateRuntime(""))
	assert.NoError(t, orchestration.ValidateRuntime("docker"))
	assert.NoError(t, orchestration.ValidateRuntime("podman"))
	assert.Error(t, orchestration.ValidateRuntime("containerd"))
}
