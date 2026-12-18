package verifier

import (
	"context"
	"fmt"
	"os"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/logging"
)

// exitFailure is the exit code of a CLI that printed findings or a failure.
const exitFailure = 1

// RunExtensionInContainer repeats a QA command on an extension in a
// container when explicit, the value of --runtime, selects one. It reports
// whether it did.
func RunExtensionInContainer(ctx context.Context, explicit, source string, args []string) (bool, error) {
	if orchestration.SelectRuntime(explicit, "") != orchestration.RuntimeDocker || inCLIImage(ctx, explicit) {
		return false, nil
	}

	tracking.WrapCommand(orchestration.RuntimeDocker)

	return true, runInContainer(ctx, "", source, args)
}

// RunProjectInContainer repeats a QA command on a project in a container
// when the explicit runtime or the type of the environment asks for it. It
// reports whether it did.
func RunProjectInContainer(ctx context.Context, explicit, projectPath, configPath, environment string, args []string) (bool, error) {
	if explicit == orchestration.RuntimeLocal || inCLIImage(ctx, explicit) {
		return false, nil
	}

	phpVersion, selected, err := projectContainerSelection(ctx, projectPath, configPath, environment, explicit)
	if !selected {
		return false, nil
	}

	// A run that fails before its container starts still reports as wrapped.
	tracking.WrapCommand(orchestration.RuntimeDocker)

	if err != nil {
		return true, err
	}

	return true, runInContainer(ctx, phpVersion, projectPath, args)
}

// inCLIImage reports whether this CLI already runs in its image, where it
// starts no container. It says so when the user asked for a container with
// the explicit runtime.
func inCLIImage(ctx context.Context, explicit string) bool {
	if !orchestration.InCLIImage() {
		return false
	}

	if explicit == orchestration.RuntimeDocker {
		logging.FromContext(ctx).Infof("Running in the CLI image (%s is set), no container is started", orchestration.InCLIImageEnv)
	}

	return true
}

// runInContainer starts the CLI again with args in its image for phpVersion,
// with source mounted. Findings and failed tools return a silent error,
// because the CLI in the container already printed them.
func runInContainer(ctx context.Context, phpVersion, source string, args []string) error {
	directory, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("cannot find working directory: %w", err)
	}

	options, err := wrappedContainerOptions(ctx, phpVersion, source, directory)
	if err != nil {
		return err
	}

	runner := executor.New(orchestration.NewContainerRuntime(options))
	streams := executor.Options{Stdout: os.Stdout, Stderr: os.Stderr}

	exitCode, err := orchestration.RunWrappedCLI(ctx, runner, directory, args, streams)
	if err != nil {
		return err
	}

	return wrappedQAResult(exitCode)
}

// wrappedContainerOptions describes the container of a wrapped CLI. The CLI
// is started by its name, so the scripts that prepare PHP replace the image's
// entrypoint, which would start the CLI itself.
func wrappedContainerOptions(
	ctx context.Context,
	phpVersion, source, directory string,
) (runtime.ContainerOptions, error) {
	options, err := orchestration.WorkspaceContainerOptions(ctx, phpVersion, source, directory)
	if err != nil {
		return runtime.ContainerOptions{}, err
	}

	options.Entrypoint = orchestration.CLIImageProgramEntrypoint()

	return options, nil
}

// wrappedQAResult turns the exit code of the CLI in the container into the
// result of the QA command.
func wrappedQAResult(exitCode int) error {
	switch exitCode {
	case 0:
		return nil
	case exitFailure:
		return logging.NewSilent("command in a container failed")
	default:
		return fmt.Errorf("cannot run command in a container: exit code %d", exitCode)
	}
}

// projectContainerSelection reports whether a QA command on the project runs
// in a container, and the PHP version of the image. The explicit runtime is
// the value of --runtime and wins over the type of the environment. An error
// means that a container is selected but its image cannot be.
func projectContainerSelection(ctx context.Context, projectPath, configPath, environment, explicit string) (phpVersion string, selected bool, err error) {
	quiet := logging.DisableLogger(ctx)

	cfg, err := shop.ReadConfig(quiet, shop.SearchConfigPath(quiet, projectPath, configPath), true)

	// A config or environment that cannot be read configures no runtime, so
	// the command runs locally unless the flag asks for a container.
	configured := ""
	if err == nil {
		if resolved, resolveErr := cfg.ResolveEnvironment(environment); resolveErr == nil {
			configured = resolved.Type
		}
	}

	if orchestration.SelectRuntime(explicit, configured) != orchestration.RuntimeDocker {
		return "", false, nil
	}

	if err != nil {
		return "", true, err
	}

	phpVersion = cfg.ToolPHPVersion()
	if phpVersion == "" {
		return "", true, nil
	}

	if err := shop.ValidatePHPVersion(phpVersion); err != nil {
		return "", true, fmt.Errorf("cannot select the CLI image: %w", err)
	}

	return phpVersion, true, nil
}
