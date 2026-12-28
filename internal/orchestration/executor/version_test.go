package executor_test

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// versionOutput answers every command with stdout and a successful exit. The
// domain tests use it for their version probes.
func versionOutput(commands *[]runtime.Command, stdout string) runtimeFunc {
	return func(_ context.Context, cmd runtime.Command, options runtime.Options) (runtime.Process, error) {
		*commands = append(*commands, cmd)

		if _, err := io.WriteString(options.Stdout, stdout); err != nil {
			return nil, err
		}

		return completedProcess{}, nil
	}
}

func TestVersionReportsProbeFailures(t *testing.T) {
	for _, tt := range []struct {
		name     string
		target   runtimeFunc
		wantErr  error
		wantText string
	}{
		{
			name: "missing executable",
			target: func(context.Context, runtime.Command, runtime.Options) (runtime.Process, error) {
				return nil, fmt.Errorf("cannot start %q: %w", "php", exec.ErrNotFound)
			},
			wantErr: exec.ErrNotFound,
		},
		{
			name: "unsuccessful exit",
			target: func(_ context.Context, _ runtime.Command, options runtime.Options) (runtime.Process, error) {
				if _, err := io.WriteString(options.Stderr, "broken installation"); err != nil {
					return nil, err
				}

				return completedProcess{
					result: runtime.Result{
						ExitCode: 3,
					},
				}, nil
			},
			wantText: "broken installation",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := executor.New(tt.target).PHP().Version(t.Context())

			require.Error(t, err)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			}
			if tt.wantText != "" {
				assert.ErrorContains(t, err, tt.wantText)
			}
		})
	}
}

func TestVersionReportsOnlyTheEndOfLongProbeOutput(t *testing.T) {
	warnings := strings.Repeat("PHP Warning:  Module \"redis\" is already loaded in Unknown on line 0\n", 1000)

	for name, write := range map[string]func(runtime.Options) int{
		"failed command": func(options runtime.Options) int {
			_, _ = io.WriteString(options.Stderr, warnings+"PHP Fatal error:  broken installation")
			return 255
		},
		"output without a version": func(options runtime.Options) int {
			_, _ = io.WriteString(options.Stdout, warnings+"broken installation")
			return 0
		},
	} {
		t.Run(name, func(t *testing.T) {
			target := runtimeFunc(func(_ context.Context, _ runtime.Command, options runtime.Options) (runtime.Process, error) {
				return completedProcess{
					result: runtime.Result{
						ExitCode: write(options),
					},
				}, nil
			})

			_, err := executor.New(target).PHP().Version(t.Context())

			require.ErrorContains(t, err, "broken installation")
			assert.Less(t, len(err.Error()), 1024, "a broken installation must not flood reports with its output")
		})
	}
}

// blockingProcess runs until its context ends, like a hanging version command.
type blockingProcess struct {
	completedProcess
	done <-chan struct{}
	err  func() error
}

func (p blockingProcess) Wait() (runtime.Result, error) {
	<-p.done
	return runtime.Result{
		ExitCode: -1,
	}, p.err()
}

func TestVersionGivesUpOnHangingCommand(t *testing.T) {
	// The bubble's fake clock lets the probe time out without waiting for it.
	synctest.Test(t, func(t *testing.T) {
		target := runtimeFunc(func(ctx context.Context, _ runtime.Command, _ runtime.Options) (runtime.Process, error) {
			return blockingProcess{
				done: ctx.Done(),
				err:  ctx.Err,
			}, nil
		})
		start := time.Now()

		_, err := executor.New(target).Node().Version(t.Context())

		assert.ErrorIs(t, err, executor.ErrVersionProbeTimeout)
		assert.NotErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 10*time.Second, time.Since(start))
	})
}
