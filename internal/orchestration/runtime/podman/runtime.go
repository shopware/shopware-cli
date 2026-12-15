// Package podman runs commands in containers of Podman. Podman's client takes
// the commands of Docker's, so this is the Docker runtime with another client
// and the options that Podman needs to behave the same.
package podman

import (
	goruntime "runtime"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
)

// New constructs a runtime that reaches the Podman client through host.
// Construction performs no external operations.
//
// It replaces the client and the engine options with what Podman needs:
//   - The user namespace keep-id. A rootless container maps the host user to
//     root, so a command that runs as the host user would be a foreign user
//     for the mounted files.
//   - The security option label=disable on Linux. SELinux hides bind mounts
//     from a container unless their files are relabelled, and the mounts are
//     the user's sources. The virtual machine of other systems shares the
//     mounts without labels.
func New(host runtime.Runtime, options docker.Options) *docker.Runtime {
	options.Binary = "podman"
	options.UserNamespace = "keep-id"
	options.SecurityOptions = nil

	if goruntime.GOOS == "linux" {
		options.SecurityOptions = []string{"label=disable"}
	}

	return docker.New(host, options)
}
