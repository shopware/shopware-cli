package docker

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/logging"
)

// removeDetached removes a container together with its anonymous volumes,
// also after ctx was cancelled. A running container is ended first, and an
// absent container is not a failure.
func (r *Runtime) removeDetached(ctx context.Context, container string) error {
	if _, err := r.runDetached(ctx, runtime.Options{}, "rm", "--force", "--volumes", container); err != nil {
		return fmt.Errorf("cannot remove container: %w", err)
	}

	return nil
}

// createContainer pulls a missing image with its progress on progress, creates
// the container and returns its ID. An interactive container keeps its input
// open for the client that starts it. The first container of a CLI process
// also removes leftovers of earlier runs.
func (r *Runtime) createContainer(ctx context.Context, options runtime.CreateContainerOptions, progress io.Writer, interactive bool) (string, error) {
	env, err := envFile(options.Env)
	if err != nil {
		return "", err
	}

	if err := checkImage(options.Image); err != nil {
		return "", err
	}

	r.removeOrphansOnce(ctx)

	if err := r.ensureImage(ctx, options.Image, progress); err != nil {
		return "", err
	}

	name := containerName()

	var input io.Reader
	if env != "" {
		input = strings.NewReader(env)
	}

	// Creation ignores cancellation, so the container is always known.
	id, err := r.runDetached(ctx, runtime.Options{Stdin: input}, r.createArgs(name, options, env != "", interactive)...)

	if cancelled := ctx.Err(); cancelled != nil {
		if err == nil {
			err = cancelled
		} else {
			err = fmt.Errorf("%w: %w", cancelled, err)
		}
	}

	if err != nil {
		// A failed creation can still leave a container behind.
		_ = r.removeDetached(ctx, name)

		return "", fmt.Errorf("cannot create container from image %q: %w", options.Image, err)
	}

	return id, nil
}

// containerName returns a name that identifies a container before the engine
// reported its ID. Its prefix tells a command's container from the CLI's
// long-lived ones, such as the proxy.
func containerName() string {
	var random [8]byte
	_, _ = rand.Read(random[:]) // Never fails.

	return "shopware-cli-run-" + hex.EncodeToString(random[:])
}

// exitCode returns the exit code the engine recorded for the container, also
// after ctx was cancelled.
func (r *Runtime) exitCode(ctx context.Context, id string) (int, error) {
	state, err := r.runDetached(ctx, runtime.Options{}, "inspect", "--format", "{{.State.Status}}|{{.State.ExitCode}}|{{.State.Error}}", id)
	if err != nil {
		return -1, fmt.Errorf("cannot inspect container: %w", err)
	}

	fields := strings.SplitN(state, "|", 3)
	if len(fields) != 3 {
		return -1, fmt.Errorf("cannot inspect container: unexpected state %q", state)
	}

	if status, failure := fields[0], fields[2]; !hasEnded(status) {
		return -1, fmt.Errorf("cannot run command in container: %s", cmp.Or(failure, "container is "+status))
	}

	code, err := strconv.Atoi(fields[1])
	if err != nil {
		return -1, fmt.Errorf("cannot inspect container: unexpected exit code %q", fields[1])
	}

	return code, nil
}

// hasEnded reports whether a container with this status has run to its end.
// Podman reports one as stopped until it cleaned up after it.
func hasEnded(status string) bool {
	return status == "exited" || status == "stopped"
}

// isStarting reports whether a container with this status does not run yet.
// Podman reports one as initialized on its way from created to running.
func isStarting(status string) bool {
	return status == "created" || status == "initialized"
}

const commandLabel = runtime.ContainerLabelRole + "=" + runtime.ContainerRoleCommand

// orphanAge is how old a stopped command container must be before it counts
// as left behind. The engine measures the age from the container's creation.
// No command runs that long, so a container that another CLI process still
// needs is never removed.
const orphanAge = "12h"

// orphansRemoved records that this CLI process removed leftover containers,
// however many runtimes exist.
var orphansRemoved atomic.Bool

// removeOrphansOnce removes stopped command containers that earlier runs left
// behind, for example after the CLI was killed. It runs with the first
// container a runtime creates, so constructing a runtime performs no engine
// call. The engine selects the containers by label and by orphanAge.
// Leftovers do not affect a command, so a failed removal is only logged. A
// removal that never reached the engine is tried again with the next
// container. One the engine refused is not, because it would fail every time.
func (r *Runtime) removeOrphansOnce(ctx context.Context) {
	if !orphansRemoved.CompareAndSwap(false, true) {
		return
	}

	_, err := r.runBounded(ctx, runtime.Options{}, "container", "prune", "--force",
		"--filter", "label="+commandLabel, "--filter", "until="+orphanAge)
	if err == nil {
		return
	}

	var refusal engineError
	if !errors.As(err, &refusal) {
		orphansRemoved.Store(false)
	}

	logging.FromContext(ctx).Debugw("Could not remove leftover containers",
		"event", "container_sweep_failed", "runtime", r.options.Binary, "error", err)
}
