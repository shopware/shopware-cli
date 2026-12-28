package executor_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

func TestCaptureModesRetainOutputWhileForwarding(t *testing.T) {
	for _, tt := range []struct {
		name                     string
		mode                     executor.CaptureMode
		stdout, stderr, combined string
	}{
		{
			name: "disabled",
			mode: executor.CaptureNone,
		},
		{
			name:   "separate",
			mode:   executor.CaptureSeparate,
			stdout: "outtail",
			stderr: "err",
		},
		{
			name:     "combined",
			mode:     executor.CaptureCombined,
			combined: "outerrtail",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var streamed bytes.Buffer

			target := runtimeFunc(func(
				_ context.Context,
				_ runtime.Command,
				opts runtime.Options,
			) (runtime.Process, error) {
				if opts.Stdout != nil {
					_, _ = io.WriteString(opts.Stdout, "out")
				}
				if opts.Stderr != nil {
					_, _ = io.WriteString(opts.Stderr, "err")
				}
				if opts.Stdout != nil {
					_, _ = io.WriteString(opts.Stdout, "tail")
				}

				return completedProcess{
					result: runtime.Result{
						ExitCode: 2,
					},
				}, nil
			})

			options := executor.Options{
				Stdout:  &streamed,
				Stderr:  &streamed,
				Capture: tt.mode,
			}
			result, err := executor.New(target).Command("tool").Run(t.Context(), options)

			var exit *runtime.ExitError
			require.ErrorAs(t, err, &exit)
			assert.Equal(t, 2, exit.Code)
			assert.Equal(t, 2, result.ExitCode)
			assert.Equal(t, "outerrtail", streamed.String())

			assert.Equal(t, tt.mode, result.Output.Mode)
			assert.Equal(t, tt.stdout, string(result.Output.Stdout))
			assert.Equal(t, tt.stderr, string(result.Output.Stderr))
			assert.Equal(t, tt.combined, string(result.Output.Combined))
		})
	}
}

func TestCaptureStopsAtLimitAndKeepsForwarding(t *testing.T) {
	var streamed bytes.Buffer
	target := runtimeFunc(func(_ context.Context, _ runtime.Command, opts runtime.Options) (runtime.Process, error) {
		_, _ = io.WriteString(opts.Stdout, "out")
		_, _ = io.WriteString(opts.Stderr, "err")
		_, _ = io.WriteString(opts.Stdout, "tail")

		return completedProcess{
			result: runtime.Result{
				ExitCode: 2,
			},
		}, nil
	})

	result, err := executor.New(target).Command("tool").Run(t.Context(), executor.Options{
		Stdout:       &streamed,
		Stderr:       &streamed,
		Capture:      executor.CaptureSeparate,
		CaptureLimit: 5,
	})

	require.ErrorIs(t, err, executor.ErrCaptureLimit)
	var exit *runtime.ExitError
	assert.NotErrorAs(t, err, &exit)
	assert.Equal(t, 2, result.ExitCode)
	assert.Equal(t, "out", string(result.Output.Stdout))
	assert.Equal(t, "er", string(result.Output.Stderr))
	assert.Equal(t, "outerrtail", streamed.String())
}

func TestInvalidCaptureDoesNotStart(t *testing.T) {
	target := runtimeFunc(func(context.Context, runtime.Command, runtime.Options) (runtime.Process, error) {
		t.Fatal("invalid settings must not start a command")
		return completedProcess{}, nil
	})

	for _, options := range []executor.Options{
		{
			Capture: 255,
		},
		{
			Capture:      executor.CaptureSeparate,
			CaptureLimit: -1,
		},
	} {
		_, err := executor.New(target).Command("tool").Start(t.Context(), options)
		require.Error(t, err)
	}
}

func TestConcurrentWaitersObserveTheCapturedOutput(t *testing.T) {
	var outputs runtime.Options
	target := runtimeFunc(func(
		_ context.Context,
		_ runtime.Command,
		opts runtime.Options,
	) (runtime.Process, error) {
		outputs = opts
		return completedProcess{}, nil
	})

	var streamed bytes.Buffer
	process, err := executor.New(target).Command("tool").Start(t.Context(), executor.Options{
		Stdout:  &streamed,
		Stderr:  &streamed,
		Capture: executor.CaptureCombined,
	})
	require.NoError(t, err)

	require.NotNil(t, outputs.Stdout)
	require.NotNil(t, outputs.Stderr)

	// Runtime writers remain live after Start, until the process completes.
	var writes sync.WaitGroup
	for _, output := range []struct {
		writer io.Writer
		data   string
	}{
		{
			writer: outputs.Stdout,
			data:   "o",
		},
		{
			writer: outputs.Stderr,
			data:   "e",
		},
	} {
		writes.Go(func() {
			for range 100 {
				_, writeErr := io.WriteString(output.writer, output.data)
				assert.NoError(t, writeErr)
			}
		})
	}
	writes.Wait()

	want := bytes.Clone(streamed.Bytes())
	require.Len(t, want, 200)
	assert.Equal(t, 100, bytes.Count(want, []byte("o")))
	assert.Equal(t, 100, bytes.Count(want, []byte("e")))

	const waiters = 10
	results := make([]executor.Result, waiters)
	errs := make([]error, waiters)
	var group sync.WaitGroup
	for i := range waiters {
		group.Go(func() { results[i], errs[i] = process.Wait() })
	}
	group.Wait()

	for i := range waiters {
		require.NoError(t, errs[i])
		require.Equal(t, want, results[i].Output.Combined)
	}

	later, err := process.Wait()
	require.NoError(t, err)
	assert.Equal(t, want, later.Output.Combined)
}

func TestCapturePreservesOutputWhenForwardingFails(t *testing.T) {
	failure := errors.New("output unavailable")
	target := runtimeFunc(func(
		_ context.Context,
		_ runtime.Command,
		opts runtime.Options,
	) (runtime.Process, error) {
		_, err := io.WriteString(opts.Stdout, "partial output")
		return completedProcess{
			result: runtime.Result{
				ExitCode: 0,
			},
			err: err,
		}, nil
	})

	options := executor.Options{
		Stdout:  failingWriter{failure},
		Capture: executor.CaptureSeparate,
	}
	result, err := executor.New(target).Command("tool").Run(t.Context(), options)

	require.ErrorIs(t, err, failure)
	assert.Equal(t, "partial output", string(result.Output.Stdout))
}

func TestCombinedCaptureKeepsEachStreamOnItsOwnWriter(t *testing.T) {
	target := runtimeFunc(func(_ context.Context, _ runtime.Command, opts runtime.Options) (runtime.Process, error) {
		_, _ = io.WriteString(opts.Stdout, "out")
		_, _ = io.WriteString(opts.Stderr, "err")

		return completedProcess{}, nil
	})
	var stdout, stderr bytes.Buffer

	result, err := executor.New(target).Command("tool").Run(t.Context(), executor.Options{
		Stdout:  &stdout,
		Stderr:  &stderr,
		Capture: executor.CaptureCombined,
	})

	require.NoError(t, err)
	assert.Equal(t, "out", stdout.String())
	assert.Equal(t, "err", stderr.String())
	assert.Equal(t, "outerr", string(result.Output.Combined))
}

func TestCombinedCaptureWithOneWriterGivesTheRuntimeOneStream(t *testing.T) {
	// A runtime keeps the order of both streams only when it gets one writer.
	for name, shared := range map[string]io.Writer{"shared writer": &bytes.Buffer{}, "no writer": nil} {
		t.Run(name, func(t *testing.T) {
			var oneStream bool
			target := runtimeFunc(func(_ context.Context, _ runtime.Command, opts runtime.Options) (runtime.Process, error) {
				oneStream = runtime.SameWriter(opts.Stdout, opts.Stderr)
				return completedProcess{}, nil
			})

			_, err := executor.New(target).Command("tool").Run(t.Context(), executor.Options{
				Stdout:  shared,
				Stderr:  shared,
				Capture: executor.CaptureCombined,
			})

			require.NoError(t, err)
			assert.True(t, oneStream)
		})
	}
}

func TestCaptureLimitKeepsTheRuntimeFailure(t *testing.T) {
	target := runtimeFunc(func(_ context.Context, _ runtime.Command, opts runtime.Options) (runtime.Process, error) {
		_, _ = io.WriteString(opts.Stdout, "too much output")

		return completedProcess{
			result: runtime.Result{
				ExitCode: -1,
			},
			err: context.Canceled,
		}, nil
	})

	_, err := executor.New(target).Command("tool").Run(t.Context(), executor.Options{
		Capture:      executor.CaptureSeparate,
		CaptureLimit: 3,
	})

	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, executor.ErrCaptureLimit)
	var exit *runtime.ExitError
	assert.NotErrorAs(t, err, &exit)
}

func TestWaitResultsOwnTheirOutput(t *testing.T) {
	for _, tt := range []struct {
		name                     string
		mode                     executor.CaptureMode
		stdout, stderr, combined string
	}{
		{
			name:   "separate",
			mode:   executor.CaptureSeparate,
			stdout: "out",
			stderr: "err",
		},
		{
			name:     "combined",
			mode:     executor.CaptureCombined,
			combined: "outerr",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := runtimeFunc(func(_ context.Context, _ runtime.Command, opts runtime.Options) (runtime.Process, error) {
				_, _ = io.WriteString(opts.Stdout, "out")
				_, _ = io.WriteString(opts.Stderr, "err")

				return completedProcess{}, nil
			})
			process, err := executor.New(target).Command("tool").Start(t.Context(), executor.Options{
				Capture: tt.mode,
			})
			require.NoError(t, err)
			first, err := process.Wait()
			require.NoError(t, err)

			for _, output := range [][]byte{first.Output.Stdout, first.Output.Stderr, first.Output.Combined} {
				for i := range output {
					output[i] = 'X'
				}
			}

			later, err := process.Wait()
			require.NoError(t, err)
			assert.Equal(t, tt.stdout, string(later.Output.Stdout))
			assert.Equal(t, tt.stderr, string(later.Output.Stderr))
			assert.Equal(t, tt.combined, string(later.Output.Combined))
		})
	}
}

func TestWaitIgnoresOutputAfterTheRuntimeAbandonsForwarding(t *testing.T) {
	// A runtime may stop waiting for a blocked caller writer and report an
	// error, as os/exec does after its wait delay.
	abandoned := errors.New("output forwarding abandoned")
	stuck := newBlockingWriter()
	t.Cleanup(stuck.release)
	lateWritten := make(chan struct{})
	target := runtimeFunc(func(_ context.Context, _ runtime.Command, opts runtime.Options) (runtime.Process, error) {
		go func() {
			defer close(lateWritten)
			_, _ = io.WriteString(opts.Stdout, "before")
			_, _ = io.WriteString(opts.Stdout, "late")
		}()
		<-stuck.entered

		return completedProcess{
			result: runtime.Result{
				ExitCode: -1,
			},
			err: abandoned,
		}, nil
	})
	process, err := executor.New(target).Command("tool").Start(t.Context(), executor.Options{
		Stdout:  stuck,
		Capture: executor.CaptureSeparate,
	})
	require.NoError(t, err)

	result, err := waitWithin(t, process, 5*time.Second)

	require.ErrorIs(t, err, abandoned)
	assert.Equal(t, "before", string(result.Output.Stdout))

	stuck.release()
	<-lateWritten
	again, err := process.Wait()
	require.ErrorIs(t, err, abandoned)
	assert.Equal(t, "before", string(again.Output.Stdout), "output written after Wait must not change the result")
}

func TestCaptureFromConcurrentStreams(t *testing.T) {
	for _, tt := range []struct {
		name         string
		mode         executor.CaptureMode
		sharedWriter bool
	}{
		{
			name:         "separate capture, one writer",
			mode:         executor.CaptureSeparate,
			sharedWriter: true,
		},
		{
			name: "separate capture, two writers",
			mode: executor.CaptureSeparate,
		},
		{
			name: "combined capture, two writers",
			mode: executor.CaptureCombined,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr := &overlapDetector{}, &overlapDetector{}
			if tt.sharedWriter {
				stderr = stdout
			}
			target := runtimeFunc(func(_ context.Context, _ runtime.Command, opts runtime.Options) (runtime.Process, error) {
				var writes sync.WaitGroup
				for _, stream := range []io.Writer{opts.Stdout, opts.Stderr} {
					writes.Go(func() {
						for range 20 {
							_, _ = io.WriteString(stream, "x")
						}
					})
				}
				writes.Wait()

				return completedProcess{}, nil
			})

			result, err := executor.New(target).Command("tool").Run(t.Context(), executor.Options{
				Stdout:  stdout,
				Stderr:  stderr,
				Capture: tt.mode,
			})

			require.NoError(t, err)
			captured := len(result.Output.Stdout) + len(result.Output.Stderr) + len(result.Output.Combined)
			assert.Equal(t, 40, captured, "every byte of both streams is retained")
			forwarded := stdout.written.Load()
			if !tt.sharedWriter {
				forwarded += stderr.written.Load()
			}
			assert.Equal(t, int32(40), forwarded, "every byte reaches the caller's writers")
			assert.Zero(t, stdout.overlaps.Load(), "a caller writer was written by both streams at once")
			assert.Zero(t, stderr.overlaps.Load(), "a caller writer was written by both streams at once")
		})
	}
}

// waitWithin fails the test when Wait does not return within limit.
func waitWithin(t *testing.T, process *executor.Process, limit time.Duration) (executor.Result, error) {
	t.Helper()

	type outcome struct {
		result executor.Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := process.Wait()
		done <- outcome{result, err}
	}()

	select {
	case waited := <-done:
		return waited.result, waited.err
	case <-time.After(limit):
		require.FailNow(t, "Wait did not return")
		return executor.Result{}, nil
	}
}

// blockingWriter blocks every write until it is released.
type blockingWriter struct {
	entered      chan struct{}
	released     chan struct{}
	enteredOnce  sync.Once
	releasedOnce sync.Once
}

func newBlockingWriter() *blockingWriter {
	return &blockingWriter{
		entered:  make(chan struct{}),
		released: make(chan struct{}),
	}
}

func (w *blockingWriter) Write(data []byte) (int, error) {
	w.enteredOnce.Do(func() { close(w.entered) })
	<-w.released

	return len(data), nil
}

func (w *blockingWriter) release() { w.releasedOnce.Do(func() { close(w.released) }) }

// overlapDetector counts the bytes written to it and writes that overlap with
// another write. Each write sleeps briefly, so overlapping writes are likely to
// be seen when the caller does not serialize them.
type overlapDetector struct {
	active   atomic.Int32
	overlaps atomic.Int32
	written  atomic.Int32
}

func (w *overlapDetector) Write(data []byte) (int, error) {
	if w.active.Add(1) > 1 {
		w.overlaps.Add(1)
	}
	time.Sleep(time.Millisecond)
	w.written.Add(int32(len(data)))
	w.active.Add(-1)

	return len(data), nil
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
