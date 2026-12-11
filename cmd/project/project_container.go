package project

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/verifier"
)

// addRuntimeFlag adds --runtime and completes its values.
func addRuntimeFlag(cmd *cobra.Command) {
	cmd.Flags().String(orchestration.RuntimeFlag, "", "Runtime for the command (local, docker), overrides the type of the selected environment")
	_ = cmd.RegisterFlagCompletionFunc(orchestration.RuntimeFlag, cobra.FixedCompletions(orchestration.Runtimes, cobra.ShellCompDirectiveNoFileComp))
}

// validateRuntimeFlag rejects a runtime the command cannot use.
func validateRuntimeFlag(cmd *cobra.Command) error {
	explicit, _ := cmd.Flags().GetString(orchestration.RuntimeFlag)

	return orchestration.ValidateRuntime(explicit)
}

// runInContainer repeats the command in a container of the CLI image when
// --runtime or the selected environment asks for it, and reports whether it
// did.
func runInContainer(cmd *cobra.Command, source string) (bool, error) {
	// The flag was validated in PreRunE.
	explicit, _ := cmd.Flags().GetString(orchestration.RuntimeFlag)

	// The wrapped CLI applies --timeout itself, so the start of the
	// container and an image pull do not count.
	return verifier.RunProjectInContainer(cmd.Context(), explicit, source, projectConfigPath, environmentName, os.Args[1:])
}
