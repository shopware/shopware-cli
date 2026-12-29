package orchestration

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/logging"
)

// exitFailure is the exit code of a CLI that already printed its failure.
const exitFailure = 1

// ProjectSettings are the settings of a project that decide whether and how
// a command runs in a container.
type ProjectSettings struct {
	// EnvironmentType is the type of the project's selected environment.
	EnvironmentType string
	// PinnedRuntime is the container engine the project pins.
	PinnedRuntime string
	// PHPVersion selects the image. Empty means the default version.
	PHPVersion string
	// AdditionalMounts are absolute host paths the container sees next to the
	// project, at the same path and writable.
	AdditionalMounts []string
}

// WrappedCommand describes a command of the CLI that can run again in a
// container of the CLI image.
type WrappedCommand struct {
	// Args are the arguments the CLI was started with.
	Args []string
	// Source is the directory the command works on. It is mounted into the
	// container.
	Source string
	// Runtime is the value of --runtime. It wins over the project's settings.
	Runtime string
	// Project holds the settings of the command's project. It is zero for a
	// command outside a project.
	Project ProjectSettings
	// Check decides whether the command can run in the described container. It
	// is optional and runs before the container starts. An error stops the run.
	// Nothing is checked for a run on the host.
	Check func(container runtime.ContainerOptions) error
}

// RunInContainer runs command again in a container of the CLI image when its
// runtime or its project selects one, and reports whether it did. A caller
// that gets false runs the command itself.
//
// A CLI that printed its failure in the container returns a silent error.
func RunInContainer(ctx context.Context, command WrappedCommand) (bool, error) {
	if err := ValidateRuntime(command.Runtime); err != nil {
		return true, err
	}

	selected, err := selectWrapped(ctx, command)
	if err != nil {
		return true, err
	}

	if selected == RuntimeLocal {
		return false, nil
	}

	tracking.WrapCommand(selected)

	return true, startWrapped(ctx, command, selected)
}

// selectWrapped returns the runtime of command. A CLI in its own image never
// starts another container.
func selectWrapped(ctx context.Context, command WrappedCommand) (string, error) {
	if command.Runtime != RuntimeLocal && InCLIImage() {
		if command.Runtime != "" {
			logging.FromContext(ctx).Infof("Running in the CLI image (%s is set), no container is started", InCLIImageEnv)
		}

		return RuntimeLocal, nil
	}

	selected, err := SelectRuntime(ctx, command.Runtime, command.Project.EnvironmentType, command.Project.PinnedRuntime)
	if err == nil && selected != RuntimeLocal && command.Runtime == "" {
		logging.FromContext(ctx).Infof("Running in a container of %s", selected)
	}

	return selected, err
}

// startWrapped runs command in a container of the CLI image on engine and
// returns the result of the CLI in it.
func startWrapped(ctx context.Context, command WrappedCommand, engine string) error {
	directory, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("cannot find working directory: %w", err)
	}

	options, err := wrappedContainerOptions(ctx, command, directory, engine)
	if err != nil {
		return err
	}

	if command.Check != nil {
		if err := command.Check(options); err != nil {
			return err
		}
	}

	runner := executor.New(NewContainerRuntime(engine, options))
	streams := executor.Options{Stdout: os.Stdout, Stderr: os.Stderr}

	exitCode, err := RunWrappedCLI(ctx, runner, directory, command.Args, streams)
	if err != nil {
		return withImageHint(err, engine)
	}

	return wrappedResult(exitCode)
}

// wrappedContainerOptions describes the container of command on engine.
// The CLI in it learns the engine for its telemetry.
func wrappedContainerOptions(ctx context.Context, command WrappedCommand, directory, engine string) (runtime.ContainerOptions, error) {
	options, err := WorkspaceContainerOptions(
		ctx,
		command.Project.PHPVersion,
		command.Source,
		directory,
		command.Project.AdditionalMounts,
	)
	if err != nil {
		return runtime.ContainerOptions{}, err
	}

	options.Env[tracking.RuntimeEnv] = engine

	return options, nil
}

// withImageHint tells the user of a development build how to build the image
// that could not be pulled, because it exists in no registry.
func withImageHint(err error, engine string) error {
	if !usesDevelopmentImage() || !errors.Is(err, docker.ErrImageUnavailable) {
		return err
	}

	task := "mise run docker-image"
	if engine == RuntimePodman {
		task = "CONTAINER_ENGINE=podman " + task
	}

	return fmt.Errorf("%w (a development build uses the image that \"%s\" builds)", err, task)
}

// wrappedResult turns the exit code of the CLI in the container into the
// result of the command.
func wrappedResult(exitCode int) error {
	switch exitCode {
	case 0:
		return nil
	case exitFailure:
		return logging.NewSilent("command in a container failed")
	default:
		return fmt.Errorf("cannot run command in a container: exit code %d", exitCode)
	}
}
