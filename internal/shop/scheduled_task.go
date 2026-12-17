package shop

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"sync"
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
// interval, each delayed by a random jitter of up to maxJitter. A run that is
// still busy when the next tick fires does not block it, but at most
// maxConcurrent runs are active at the same time; ticks beyond that are
// skipped. A run that exceeds runTimeout is stopped, and its slot is only
// released once its process has exited. It blocks until the context is
// cancelled and all runs have stopped.
func RunScheduledTasks(ctx context.Context, interval, maxJitter, runTimeout time.Duration, maxConcurrent int, start StartScheduledTaskRunFunc) error {
	if interval <= 0 {
		return errors.New("cannot run scheduled tasks without a positive interval")
	}

	if runTimeout <= 0 {
		return errors.New("cannot run scheduled tasks without a positive run timeout")
	}

	if maxConcurrent < 1 {
		return errors.New("cannot run scheduled tasks with fewer than one concurrent run")
	}

	slots := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup

	spawn := func() {
		select {
		case slots <- struct{}{}:
		default:
			logging.FromContext(ctx).Warnf("Skipping scheduled task run, %d runs are still active", maxConcurrent)
			return
		}

		runCtx, runCancel := context.WithTimeout(ctx, runTimeout)

		cmd, err := start(runCtx)
		if err != nil {
			runCancel()
			<-slots
			logging.FromContext(ctx).Errorf("Cannot start scheduled task run: %v", err)
			return
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			defer runCancel()

			err := cmd.Run()

			switch {
			case ctx.Err() != nil:
				// The runner is shutting down, so stopped runs are expected.
			case runCtx.Err() != nil:
				logging.FromContext(ctx).Errorf("Scheduled task run did not finish within %s and was stopped", runTimeout)
			case err != nil:
				logging.FromContext(ctx).Errorf("Scheduled task run failed: %v", err)
			}
		}()
	}

	// spawnWithJitter reports false when the context got cancelled while
	// waiting for the jitter to pass.
	spawnWithJitter := func() bool {
		if maxJitter > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(rand.N(maxJitter)):
			}
		}

		spawn()

		return true
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for ok := spawnWithJitter(); ok; {
		select {
		case <-ctx.Done():
			ok = false
		case <-ticker.C:
			ok = spawnWithJitter()
		}
	}

	wg.Wait()

	return nil
}
