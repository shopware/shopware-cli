package podman_test

import (
	goruntime "runtime"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/podman"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
)

func TestCommandRunsThroughThePodmanClient(t *testing.T) {
	host := runtimetest.New(func(command runtime.Command) runtimetest.Reply {
		switch command.Args[0] {
		case "create":
			return runtimetest.Reply{Stdout: "0123456789abcdef\n"}
		case "inspect":
			return runtimetest.Reply{Stdout: "exited|3|\n"}
		default:
			return runtimetest.Reply{}
		}
	})

	process, err := podman.New(host, docker.Options{Image: "tools:1", User: "1000:1000"}).
		Start(t.Context(), runtime.Command{Name: "false"}, runtime.Options{})
	require.NoError(t, err)

	result, err := process.Wait()

	require.NoError(t, err)
	assert.Equal(t, 3, result.ExitCode)
	assert.Empty(t, host.Started("docker"))

	var created []string

	for _, call := range host.Started("podman") {
		if call.Args[0] == "create" {
			created = call.Args
		}
	}

	assert.Subset(t, created, []string{"--userns", "keep-id"})
	assert.Equal(t, goruntime.GOOS == "linux", slices.Contains(created, "label=disable"))
}
