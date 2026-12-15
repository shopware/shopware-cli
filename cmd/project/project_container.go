package project

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/shop"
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
// container does not count.
func runInContainer(cmd *cobra.Command, source string) (bool, error) {
	ctx := cmd.Context()
	explicit, _ := cmd.Flags().GetString(orchestration.RuntimeFlag)

	return orchestration.RunInContainer(ctx, orchestration.WrappedCommand{
		Args:    os.Args[1:],
		Source:  source,
		Runtime: explicit,
		Project: func() (orchestration.ProjectSettings, error) {
			settings, err := shop.ReadContainerSettings(ctx, source, projectConfigPath, environmentName)

			return orchestration.ProjectSettings(settings), err
		},
	})
}
