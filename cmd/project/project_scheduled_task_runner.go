package project

import (
	"context"
	"os"
	"os/exec"
	"time"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/shop"
)

var projectScheduledTaskRunnerCmd = &cobra.Command{
	Use:   "scheduled-task-runner",
	Short: "Run Shopware scheduled tasks every minute",
	Long: `Spawn a short-lived scheduled task run every minute, delayed by a random
jitter of up to 30 seconds. Jitter distributes task starts across multiple
instances to avoid a thundering herd of simultaneous executions, and can be
adjusted or disabled with --max-jitter.

Each run executes a single scheduled task cycle and exits, so no long-running
PHP process lingers. When a run takes longer than a minute, the next one is
started anyway, but never more than two runs are active at the same time. A run
that takes longer than ten minutes is stopped.

The project must run Shopware 6.5.5.0 or newer, which is the first version that
can execute a single scheduled task cycle.`,
	Args: cobra.NoArgs,
	RunE: func(cobraCmd *cobra.Command, _ []string) error {
		isVerbose, _ := cobraCmd.Flags().GetBool("verbose")
		gracefulStopLimit, _ := cobraCmd.Flags().GetUint("graceful-stop-limit")
		maxJitter, _ := cobraCmd.Flags().GetDuration("max-jitter")

		projectRoot, err := shop.FindClosestShopwareProject(false)
		if err != nil {
			return err
		}

		cmdExecutor, err := resolveExecutor(cobraCmd, projectRoot)
		if err != nil {
			return err
		}

		runArgs, err := shop.ScheduledTaskRunArgs(projectRoot, isVerbose)
		if err != nil {
			return err
		}

		cancelCtx, cancel := context.WithCancel(cobraCmd.Context())
		cancelOnTermination(cancelCtx, cancel)

		startRun := func(ctx context.Context) (*exec.Cmd, error) {
			p := cmdExecutor.ConsoleCommand(ctx, runArgs...)
			p.Cmd.Stdout = os.Stdout
			p.Cmd.Stderr = os.Stderr
			p.Cmd.WaitDelay = time.Second
			p.Cmd.Cancel = func() error {
				stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer stopCancel()
				_ = p.Stop(stopCtx)

				return gracefulStop(p.Cmd, gracefulStopLimit)
			}

			return p.Cmd, nil
		}

		return shop.RunScheduledTasks(cancelCtx, time.Minute, maxJitter, 10*time.Minute, 2, startRun)
	},
}

func init() {
	projectRootCmd.AddCommand(projectScheduledTaskRunnerCmd)
	projectScheduledTaskRunnerCmd.PersistentFlags().Bool("verbose", false, "Enable verbose scheduled task output")
	projectScheduledTaskRunnerCmd.PersistentFlags().Uint("graceful-stop-limit", 0, "Seconds to wait for running tasks to stop gracefully (0 = force-stop immediately)")
	projectScheduledTaskRunnerCmd.PersistentFlags().Duration("max-jitter", 30*time.Second, "Maximum random delay before each run (0 = disable jitter)")
}
