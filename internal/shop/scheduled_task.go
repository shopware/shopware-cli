package shop

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"time"

	"github.com/shopware/shopware-cli/logging"
)

// StartScheduledTaskRunFunc creates and fully configures a single scheduled
// task run process. It must not start it.
type StartScheduledTaskRunFunc func(ctx context.Context) (*exec.Cmd, error)

// ScheduledTaskRunArgs returns the console arguments for a single scheduled
// task cycle that exits afterwards. It builds on --no-wait, which Shopware
// added in 6.5.5.0.
func ScheduledTaskRunArgs(projectRoot string, verbose bool) ([]string, error) {
	supported, err := IsShopwareVersion(projectRoot, ">=6.5.5.0")
	if err != nil {
		return nil, fmt.Errorf("cannot determine the Shopware version: %w", err)
	}

	if !supported {
		return nil, errors.New("cannot run scheduled tasks with Shopware older than 6.5.5.0")
	}

	args := []string{"scheduled-task:run", "--no-wait"}

	if verbose {
		args = append(args, "-vvv")
	}

	return args, nil
}

// RunScheduledTasks starts a scheduled task run immediately and then once per
// interval, each delayed by a random jitter of up to maxJitter. Only one run is
// active at a time, so a run that is still busy when the next tick fires delays
// it. A run that exceeds runTimeout is stopped. It blocks until the context is
// cancelled and the active run has stopped.
func RunScheduledTasks(ctx context.Context, interval, maxJitter, runTimeout time.Duration, start StartScheduledTaskRunFunc) error {
	if interval <= 0 {
		return errors.New("cannot run scheduled tasks without a positive interval")
	}

	if runTimeout <= 0 {
		return errors.New("cannot run scheduled tasks without a positive run timeout")
	}

	run := func() {
		runCtx, runCancel := context.WithTimeout(ctx, runTimeout)
		defer runCancel()

		cmd, err := start(runCtx)
		if err != nil {
			logging.FromContext(ctx).Errorf("Cannot start scheduled task run: %v", err)
			return
		}

		err = cmd.Run()

		switch {
		case ctx.Err() != nil:
			// The runner is shutting down, so stopped runs are expected.
		case runCtx.Err() != nil:
			logging.FromContext(ctx).Errorf("Scheduled task run did not finish within %s and was stopped", runTimeout)
		case err != nil:
			logging.FromContext(ctx).Errorf("Scheduled task run failed: %v", err)
		}
	}

	// runWithJitter reports false when the context got cancelled before or
	// while waiting for the jitter to pass. A run that outlives the context
	// leaves a tick pending, so the cancellation has to be checked here too.
	runWithJitter := func() bool {
		if ctx.Err() != nil {
			return false
		}

		if maxJitter > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(rand.N(maxJitter)):
			}
		}

		run()

		return true
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for ok := runWithJitter(); ok; {
		select {
		case <-ctx.Done():
			ok = false
		case <-ticker.C:
			ok = runWithJitter()
		}
	}

	return nil
}
