package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/logging"
)

// addRuntimeFlag adds --runtime and completes its values.
func addRuntimeFlag(cmd *cobra.Command) {
	cmd.Flags().String(orchestration.RuntimeFlag, "", "Runtime for the command (local, docker, podman), overrides the type of the selected environment")
	_ = cmd.RegisterFlagCompletionFunc(orchestration.RuntimeFlag, cobra.FixedCompletions(orchestration.Runtimes, cobra.ShellCompDirectiveNoFileComp))
}

// validateRuntimeFlag rejects a runtime the command cannot use.
func validateRuntimeFlag(cmd *cobra.Command) error {
	explicit, _ := cmd.Flags().GetString(orchestration.RuntimeFlag)

	return orchestration.ValidateRuntime(explicit)
}

// runInContainer repeats the command in a container of the CLI image when
// --runtime or the selected environment asks for it, and reports whether it
// did. The wrapped CLI applies --timeout itself, so the start of the
// container does not count. With onlyLocal the command ignores extensions that
// are installed through Composer.
func runInContainer(cmd *cobra.Command, source string, onlyLocal bool) (bool, error) {
	ctx := cmd.Context()
	explicit, _ := cmd.Flags().GetString(orchestration.RuntimeFlag)

	done, err := orchestration.RunInContainer(ctx, orchestration.WrappedCommand{
		Args:    os.Args[1:],
		Source:  source,
		Runtime: explicit,
		Project: shop.ReadContainerSettings(ctx, source, projectConfigPath, environmentName),
		Check: func(container runtime.ContainerOptions) error {
			missing := func(path string) string {
				return orchestration.MissingPath(container.Mounts, path)
			}

			return checkLinkedExtensions(ctx, source, onlyLocal, missing)
		},
	})

	return done, withMountHint(ctx, source, err)
}

// checkLinkedExtensions reports symlinked extensions the container lacks. It
// logs nothing, because the run in the container reads the configs again and
// reports their problems.
func checkLinkedExtensions(ctx context.Context, project string, onlyLocal bool, missing func(path string) string) error {
	quiet := logging.DisableLogger(ctx)
	options := extension.LinkedExtensionsOptions{OnlyLocal: onlyLocal}

	// The run in the container takes the ignored extensions from the project's
	// default config as well, also with --project-config.
	if cfg, err := shop.ReadConfig(quiet, shop.SearchConfigPath(quiet, project, ""), true); err == nil {
		options.Ignored = cfg.IgnoredExtensions()
	}

	return extension.CheckLinkedExtensions(quiet, project, options, missing)
}

// withMountHint points to the config key for the paths a container sees. What
// it sees outside the project is the user's decision, so linked extensions are
// not mounted for them.
func withMountHint(ctx context.Context, project string, err error) error {
	var (
		linked *extension.LinkedExtensionsError
		mount  *orchestration.AdditionalMountError
	)

	switch {
	case errors.As(err, &linked):
		return fmt.Errorf(
			"%w: add the paths to \"docker.additional_mounts\" in %s or use --%s %s",
			err,
			localConfigName(ctx, project),
			orchestration.RuntimeFlag,
			orchestration.RuntimeLocal,
		)
	case errors.As(err, &mount):
		return fmt.Errorf("%w (check \"docker.additional_mounts\" in the project config)", err)
	default:
		return err
	}
}

// localConfigName returns the personal config file of the project, relative
// to the project when it is in there.
func localConfigName(ctx context.Context, project string) string {
	quiet := logging.DisableLogger(ctx)
	name := shop.LocalConfigFileName(shop.SearchConfigPath(quiet, project, projectConfigPath))

	relative, err := filepath.Rel(project, name)
	if err != nil || !filepath.IsLocal(relative) {
		return name
	}

	return relative
}
