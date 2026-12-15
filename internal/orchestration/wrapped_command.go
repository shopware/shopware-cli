package orchestration

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"

	"charm.land/huh/v2"
	"github.com/mattn/go-isatty"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui"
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
	// Project reads the settings of the command's project. It is nil for a
	// command outside a project and is only called when a container is
	// possible. Its error fails the command only when the command runs in a
	// container, because a local run reports the project's problems itself.
	Project func() (ProjectSettings, error)
}

// RunInContainer runs command again in a container of the CLI image when its
// runtime or its project selects one, and reports whether it did. A caller
// that gets false runs the command itself.
//
// It asks for the container engine when several are installed and none is
// pinned. Without a terminal it takes the first of them, which is Docker. A
// CLI that printed its failure in the container returns a silent error.
func RunInContainer(ctx context.Context, command WrappedCommand) (bool, error) {
	if err := ValidateRuntime(command.Runtime); err != nil {
		return true, err
	}

	selected, settings, err := selectWrapped(ctx, command)
	if err != nil {
		return true, err
	}

	if selected == RuntimeLocal {
		return false, nil
	}

	return true, startWrapped(ctx, command, selected, settings.PHPVersion)
}

// selectWrapped returns the runtime of command and the settings of its
// project. It marks the run as wrapped as soon as the engine is known, so a
// run that fails on its project settings still reports as wrapped.
func selectWrapped(ctx context.Context, command WrappedCommand) (string, ProjectSettings, error) {
	if command.Runtime == RuntimeLocal {
		return RuntimeLocal, ProjectSettings{}, nil
	}

	if InCLIImage() {
		if command.Runtime != "" {
			logging.FromContext(ctx).Infof("Running in the CLI image (%s is set), no container is started", InCLIImageEnv)
		}

		return RuntimeLocal, ProjectSettings{}, nil
	}

	var (
		settings    ProjectSettings
		settingsErr error
	)

	if command.Project != nil {
		settings, settingsErr = command.Project()
	}

	selected, err := SelectRuntime(command.Runtime, settings.EnvironmentType, settings.PinnedRuntime)

	var undecided *UndecidedRuntimeError

	asked := false

	if errors.As(err, &undecided) && settingsErr == nil {
		asked = canAsk(ctx)
		if asked {
			selected, err = askRuntime(ctx, undecided.Installed)
		} else {
			selected, err = undecided.Installed[0], nil
		}
	}

	if err != nil {
		return "", settings, cmp.Or(settingsErr, err)
	}

	if selected == RuntimeLocal {
		return RuntimeLocal, settings, nil
	}

	tracking.WrapCommand(selected)

	if settingsErr != nil {
		return "", settings, settingsErr
	}

	if command.Runtime == "" && !asked {
		logging.FromContext(ctx).Infof("Running in a container of %s", selected)
	}

	return selected, settings, nil
}

// startWrapped runs command in a container of the CLI image for phpVersion
// on engine and returns the result of the CLI in it.
func startWrapped(ctx context.Context, command WrappedCommand, engine, phpVersion string) error {
	directory, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("cannot find working directory: %w", err)
	}

	options, err := wrappedContainerOptions(ctx, phpVersion, command.Source, directory, engine)
	if err != nil {
		return err
	}

	runner := executor.New(NewContainerRuntime(engine, options))
	streams := executor.Options{Stdout: os.Stdout, Stderr: os.Stderr}

	exitCode, err := RunWrappedCLI(ctx, runner, directory, command.Args, streams)
	if err != nil {
		return withImageHint(err, engine)
	}

	return wrappedResult(exitCode)
}

// wrappedContainerOptions describes the container of a wrapped CLI on engine.
// The CLI in it learns the engine for its telemetry.
func wrappedContainerOptions(ctx context.Context, phpVersion, source, directory, engine string) (runtime.ContainerOptions, error) {
	options, err := WorkspaceContainerOptions(ctx, phpVersion, source, directory)
	if err != nil {
		return runtime.ContainerOptions{}, err
	}

	options.Env[tracking.RuntimeEnv] = engine

	return options, nil
}

// canAsk reports whether the user can answer a question. The question is
// drawn on stderr, so a redirected stderr would hide it.
func canAsk(ctx context.Context) bool {
	return system.IsInteractionEnabled(ctx) && isatty.IsTerminal(os.Stderr.Fd())
}

// askRuntime lets the user choose one of the installed container engines.
func askRuntime(ctx context.Context, installed []string) (string, error) {
	selected := installed[0]

	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Several container engines are installed. Which one runs the command?").
			Options(huh.NewOptions(installed...)...).
			Value(&selected),
	)).WithTheme(tui.ShopwareTheme()).WithOutput(os.Stderr)

	err := form.RunWithContext(ctx)
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}

	if errors.Is(err, huh.ErrUserAborted) {
		return "", tracking.NewCancelled("no container engine chosen")
	}

	if err != nil {
		return "", fmt.Errorf("cannot choose a container engine: %w", err)
	}

	logging.FromContext(ctx).Infof("Pin the engine with \"container.runtime: %s\" in the project config or with %s to skip this question", selected, ContainerRuntimeEnv)

	return selected, nil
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
