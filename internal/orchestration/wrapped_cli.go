package orchestration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// cliProgram is the name of the CLI in its image.
const cliProgram = "shopware-cli"

// runtimeFlag is RuntimeFlag as it appears in the arguments of a command.
const runtimeFlag = "--" + RuntimeFlag

// mergeOutput is a command prefix that redirects stderr to stdout.
var mergeOutput = []string{"sh", "-c", `exec "$@" 2>&1`, "sh"}

// RunWrappedCLI starts the CLI with args in directory and returns its exit
// code. The runner must run commands in a container of the CLI image. The
// CLI gets the args without --runtime. An error means that the CLI did not
// start or that the runtime could not complete the run.
func RunWrappedCLI(ctx context.Context, runner *executor.Executor, directory string, args []string, streams executor.Options) (int, error) {
	cli := wrappedCLICommand(args, streams)

	process, err := runner.Command(cli[0], cli[1:]...).WithDir(directory).Start(ctx, streams)
	if err != nil {
		return -1, startError(ctx, err)
	}

	result, err := process.Wait()

	var exit *runtime.ExitError

	switch {
	case err == nil || errors.As(err, &exit):
		return result.ExitCode, nil
	case ctx.Err() != nil:
		return -1, context.Cause(ctx)
	default:
		return -1, fmt.Errorf("cannot complete command in a container: %w", err)
	}
}

// wrappedCLICommand returns the command that starts the CLI with args.
func wrappedCLICommand(args []string, streams executor.Options) []string {
	// The host CLI already prints the AI hint.
	cli := slices.Concat([]string{cliProgram, "--no-ai-hint"}, withoutRuntimeFlag(args))

	// Stdout and stderr of a container can arrive out of order. Merge them
	// in the container when both go to the same place.
	if sameDestination(streams) {
		cli = slices.Concat(mergeOutput, cli)
	}

	return cli
}

// withoutRuntimeFlag returns args without the --runtime flag. The wrapped CLI
// runs its command locally and needs no selection.
func withoutRuntimeFlag(args []string) []string {
	kept := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--":
			// Everything behind the terminator is an argument.
			return append(kept, args[i:]...)
		case args[i] == runtimeFlag:
			// The value is the next argument.
			i++
		case strings.HasPrefix(args[i], runtimeFlag+"="):
		default:
			kept = append(kept, args[i])
		}
	}

	return kept
}

// sameDestination reports whether both output streams are the same file,
// terminal or pipe.
func sameDestination(streams executor.Options) bool {
	stdout, isFile := streams.Stdout.(*os.File)
	if !isFile {
		return false
	}

	stderr, isFile := streams.Stderr.(*os.File)
	if !isFile {
		return false
	}

	out, outErr := stdout.Stat()
	errOut, errErr := stderr.Stat()

	return outErr == nil && errErr == nil && os.SameFile(out, errOut)
}

// startError explains why the container did not start.
func startError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case errors.Is(err, exec.ErrNotFound):
		return fmt.Errorf("cannot run in a container, install Docker or use \"%s %s\": %w", runtimeFlag, RuntimeLocal, err)
	case usesDevelopmentImage():
		return fmt.Errorf("cannot run in a container: %w (a development build uses the image that \"mise run docker-image\" builds)", err)
	default:
		return fmt.Errorf("cannot run in a container: %w", err)
	}
}
