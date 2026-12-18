package shop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduledTaskRunArgs(t *testing.T) {
	writeLock := func(t *testing.T, version string) string {
		t.Helper()
		dir := t.TempDir()
		lock := `{"packages":[{"name":"shopware/core","version":"` + version + `"}]}`
		require.NoError(t, os.WriteFile(filepath.Join(dir, "composer.lock"), []byte(lock), 0o644))
		return dir
	}

	t.Run("supported version uses no-wait", func(t *testing.T) {
		args, err := ScheduledTaskRunArgs(writeLock(t, "6.7.3.1"), false)
		require.NoError(t, err)
		assert.Equal(t, []string{"scheduled-task:run", "--no-wait"}, args)
	})

	t.Run("verbose adds the verbosity flag", func(t *testing.T) {
		args, err := ScheduledTaskRunArgs(writeLock(t, "6.5.5.0"), true)
		require.NoError(t, err)
		assert.Equal(t, []string{"scheduled-task:run", "--no-wait", "-vvv"}, args)
	})

	t.Run("older version is rejected", func(t *testing.T) {
		_, err := ScheduledTaskRunArgs(writeLock(t, "6.5.4.1"), false)
		require.Error(t, err)
	})

	t.Run("unknown version is rejected", func(t *testing.T) {
		_, err := ScheduledTaskRunArgs(t.TempDir(), false)
		require.ErrorIs(t, err, ErrNoComposerFileFound)
	})
}

func TestRunScheduledTasks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires the true and sleep binaries")
	}

	t.Run("invalid interval", func(t *testing.T) {
		require.Error(t, RunScheduledTasks(t.Context(), 0, 0, time.Hour, nil))
	})

	t.Run("invalid run timeout", func(t *testing.T) {
		require.Error(t, RunScheduledTasks(t.Context(), time.Millisecond, 0, 0, nil))
	})

	t.Run("runs immediately and on every tick", func(t *testing.T) {
		var runs atomic.Int32

		start := func(ctx context.Context) (*exec.Cmd, error) {
			runs.Add(1)
			return exec.CommandContext(ctx, "true"), nil
		}

		ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel()

		require.NoError(t, RunScheduledTasks(ctx, 50*time.Millisecond, 0, time.Hour, start))

		// One immediate run plus at least one tick.
		assert.GreaterOrEqual(t, runs.Load(), int32(2))
	})

	t.Run("jitter delays each run once", func(t *testing.T) {
		var runs atomic.Int32

		start := func(ctx context.Context) (*exec.Cmd, error) {
			runs.Add(1)
			return exec.CommandContext(ctx, "true"), nil
		}

		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()

		require.NoError(t, RunScheduledTasks(ctx, time.Hour, 50*time.Millisecond, time.Hour, start))

		assert.Equal(t, int32(1), runs.Load())
	})

	t.Run("cancel during jitter skips the run", func(t *testing.T) {
		var runs atomic.Int32

		start := func(ctx context.Context) (*exec.Cmd, error) {
			runs.Add(1)
			return exec.CommandContext(ctx, "true"), nil
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		require.NoError(t, RunScheduledTasks(ctx, time.Hour, time.Hour, time.Hour, start))

		assert.Equal(t, int32(0), runs.Load())
	})

	t.Run("runs one process at a time", func(t *testing.T) {
		var mu sync.Mutex
		active, maxActive, runs := 0, 0, 0

		start := func(ctx context.Context) (*exec.Cmd, error) {
			mu.Lock()
			active++
			runs++
			maxActive = max(maxActive, active)
			mu.Unlock()

			cmd := exec.CommandContext(ctx, "sleep", "10")
			cmd.Cancel = func() error {
				mu.Lock()
				active--
				mu.Unlock()
				return cmd.Process.Kill()
			}

			return cmd, nil
		}

		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()

		require.NoError(t, RunScheduledTasks(ctx, 20*time.Millisecond, 0, time.Hour, start))

		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, 1, maxActive)
		assert.Equal(t, 1, runs)
	})

	t.Run("start errors do not stop the runner", func(t *testing.T) {
		var attempts atomic.Int32

		start := func(_ context.Context) (*exec.Cmd, error) {
			attempts.Add(1)
			return nil, errors.New("boom")
		}

		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()

		require.NoError(t, RunScheduledTasks(ctx, 20*time.Millisecond, 0, time.Hour, start))

		assert.GreaterOrEqual(t, attempts.Load(), int32(3))
	})

	t.Run("stops runs that exceed the run timeout", func(t *testing.T) {
		var runs atomic.Int32
		var prev *exec.Cmd

		start := func(ctx context.Context) (*exec.Cmd, error) {
			// The previous run must be reaped before the next one starts.
			if prev != nil {
				assert.NotNil(t, prev.ProcessState)
			}

			runs.Add(1)
			prev = exec.CommandContext(ctx, "sleep", "10")

			return prev, nil
		}

		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()

		require.NoError(t, RunScheduledTasks(ctx, 20*time.Millisecond, 0, 50*time.Millisecond, start))

		// Without the run timeout, the first run would block the runner.
		assert.GreaterOrEqual(t, runs.Load(), int32(3))
	})
}
