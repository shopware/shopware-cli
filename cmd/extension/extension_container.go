package extension

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/verifier"
)

// addRuntimeFlag adds --runtime and completes its values.
func addRuntimeFlag(cmd *cobra.Command) {
	cmd.Flags().String(orchestration.RuntimeFlag, orchestration.RuntimeLocal, "Runtime for the command (local, docker, podman)")
	_ = cmd.RegisterFlagCompletionFunc(orchestration.RuntimeFlag, cobra.FixedCompletions(orchestration.Runtimes, cobra.ShellCompDirectiveNoFileComp))
}

// validateRuntimeFlag rejects a runtime the command cannot use.
func validateRuntimeFlag(cmd *cobra.Command) error {
	explicit, _ := cmd.Flags().GetString(orchestration.RuntimeFlag)

	return orchestration.ValidateRuntime(explicit)
}

// runInContainer repeats the command in a container of the CLI image when
// --runtime asks for it, and reports whether it did. The wrapped CLI applies
// --timeout itself, so the start of the container does not count. The names
// of the selected tools decide which configs must be complete in the
// container.
func runInContainer(cmd *cobra.Command, source string, tools []string) (bool, error) {
	explicit, _ := cmd.Flags().GetString(orchestration.RuntimeFlag)

	return orchestration.RunInContainer(cmd.Context(), orchestration.WrappedCommand{
		Args:    os.Args[1:],
		Source:  source,
		Runtime: explicit,
		Check: func(container runtime.ContainerOptions) error {
			missing := func(path string) string {
				return orchestration.MissingPath(container.Mounts, path)
			}

			return withStartHint(verifier.CheckOutsideReferences(source, tools, missing))
		},
	})
}

// withStartHint tells the user how to run the command when the container
// lacks files that the extension refers to.
func withStartHint(err error) error {
	var problem *verifier.OutsideReferenceError
	if !errors.As(err, &problem) {
		return err
	}

	if problem.StartDirectory == "" {
		return fmt.Errorf("%w: use --%s %s", err, orchestration.RuntimeFlag, orchestration.RuntimeLocal)
	}

	return fmt.Errorf(
		"%w: start the command in %s with the path %s, or use --%s %s",
		err,
		problem.StartDirectory,
		problem.ExtensionPath,
		orchestration.RuntimeFlag,
		orchestration.RuntimeLocal,
	)
}
