// Package docker runs commands in containers of Docker or a compatible
// container engine, which it reaches through the engine's client.
package docker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/logging"
)

const defaultBinary = "docker"

// Options configures a Runtime. All fields but Binary describe the containers
// of its commands.
type Options struct {
	// Binary is the engine client. Empty means docker.
	Binary string
	// Image is the image every command's container is created from.
	Image string
	// Entrypoint is started in place of the image's entrypoint and gets the
	// command to run as its arguments. Empty keeps the image's entrypoint.
	Entrypoint []string
	// Mounts are made available in every command's container.
	Mounts []runtime.ContainerMount
	// Env is set for every command. A command's own value wins.
	Env map[string]string
	// User runs the command as this user, as "uid:gid" or a name. Empty keeps
	// the image's user.
	User string
	// UserNamespace is the user namespace of a container that runs as User,
	// unless that user is root. Empty keeps the engine's default.
	UserNamespace string
	// SecurityOptions are added to the security options of every container.
	SecurityOptions []string
}

// Runtime runs each command in a container of its own and removes it
// afterwards.
type Runtime struct {
	host    runtime.Runtime
	options Options
}

var _ runtime.Runtime = (*Runtime)(nil)

// New constructs a runtime that reaches the engine client through host.
// Construction performs no external operations.
func New(host runtime.Runtime, options Options) *Runtime {
	options.Binary = cmp.Or(options.Binary, defaultBinary)
	options.Entrypoint = slices.Clone(options.Entrypoint)
	options.Mounts = slices.Clone(options.Mounts)
	options.Env = maps.Clone(options.Env)
	options.SecurityOptions = slices.Clone(options.SecurityOptions)

	return &Runtime{host: host, options: options}
}

// WithImage returns a runtime whose commands run in containers of image. It
// shares everything else with r, which stays unchanged.
func (r *Runtime) WithImage(image string) *Runtime {
	derived := *r
	derived.options.Image = image

	return &derived
}

// WithUser returns a runtime whose commands run as user, see WithImage.
func (r *Runtime) WithUser(user string) *Runtime {
	derived := *r
	derived.options.User = user

	return &derived
}

// WithMounts returns a runtime whose commands also get these mounts, see
// WithImage. A mount replaces one of r that has the same target.
func (r *Runtime) WithMounts(mounts ...runtime.ContainerMount) *Runtime {
	derived := *r
	derived.options.Mounts = slices.Clone(r.options.Mounts)

	for _, mount := range mounts {
		at := slices.IndexFunc(derived.options.Mounts, func(existing runtime.ContainerMount) bool {
			return existing.Target == mount.Target
		})
		if at < 0 {
			derived.options.Mounts = append(derived.options.Mounts, mount)
		} else {
			derived.options.Mounts[at] = mount
		}
	}

	return &derived
}

// WithoutMounts returns a runtime whose commands get no mounts, see WithImage.
// Followed by WithMounts it replaces the mounts of r.
func (r *Runtime) WithoutMounts() *Runtime {
	derived := *r
	derived.options.Mounts = nil

	return &derived
}

// Start creates a container for the command and starts it with the caller's
// streams attached. A missing image is pulled first, with progress on Stderr.
// The command is passed to the image's entrypoint, or to the configured one.
// An image without an entrypoint starts the command directly. An executable
// that is missing in the image ends with exit code 127. Cancellation asks the
// command to terminate and kills it after the grace period of its options. The
// container is removed after completion and after cancellation, also when
// nobody calls Wait.
func (r *Runtime) Start(ctx context.Context, command runtime.Command, streams runtime.Options) (runtime.Process, error) {
	if streams.TTY {
		return nil, fmt.Errorf("cannot start container command with a terminal: %w", runtime.ErrUnsupported)
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("cannot start container command: %w", err)
	}

	interactive := streams.Stdin != nil

	// Without an entrypoint the engine passes the arguments to the image's own.
	entrypoint, args := "", slices.Concat([]string{command.Name}, command.Args)
	if len(r.options.Entrypoint) > 0 {
		entrypoint, args = r.options.Entrypoint[0], slices.Concat(r.options.Entrypoint[1:], args)
	}

	env := map[string]string{}
	maps.Copy(env, r.options.Env)
	maps.Copy(env, command.Env)

	id, err := r.createContainer(ctx, runtime.CreateContainerOptions{
		Image:      r.options.Image,
		Entrypoint: entrypoint,
		Args:       args,
		Dir:        command.Dir,
		User:       r.options.User,
		Env:        env,
		Mounts:     r.options.Mounts,
		Labels:     map[string]string{runtime.ContainerLabelRole: runtime.ContainerRoleCommand},
	}, streams.Stderr, interactive)
	if err != nil {
		return nil, err
	}

	attach := []string{"start", "--attach"}
	if interactive {
		attach = append(attach, "--interactive")
	}

	// The client outlives a cancelled context, because it forwards what the
	// command prints while it terminates. The process ends it when needed.
	clientCommand := runtime.Command{Name: r.options.Binary, Args: append(attach, id)}
	client, err := r.host.Start(context.WithoutCancel(ctx), clientCommand, streams)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("cannot start container: %w", err), r.removeDetached(ctx, id))
	}

	process := &disposableProcess{
		rt:      r,
		id:      id,
		client:  client,
		logger:  logging.FromContext(ctx).With("runtime", r.options.Binary, "container", shortID(id)),
		started: time.Now(),
		grace:   streams.EffectiveGracePeriod(),
		exited:  make(chan struct{}),
		done:    make(chan struct{}),
	}
	// The environment is left out because it can hold credentials.
	process.logger.Debugw("Started container command", "event", "container_started", "image", r.options.Image,
		"executable", command.Name, "directory", command.Dir, "arguments", command.Args)

	go process.reap(ctx, context.AfterFunc(ctx, func() { process.terminateOnCancel(ctx) }))

	return process, nil
}
