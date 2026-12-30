package executor

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// DefaultCaptureLimit bounds the bytes retained across both streams
// combined for one command when Options.CaptureLimit is zero.
const DefaultCaptureLimit = 128 << 20

// ErrCaptureLimit reports that a command wrote more output than is retained.
// The captured output is cut off at the limit. Forwarding is not affected.
var ErrCaptureLimit = errors.New("captured output exceeds the limit")

// capture retains output from both streams for one command invocation.
type capture struct {
	// mu guards the retained output only. Forwarding runs outside of it, so a
	// blocked caller writer cannot delay Wait.
	mu       sync.Mutex
	mode     CaptureMode
	limit    int
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	combined bytes.Buffer
	exceeded bool
	// frozen ends retention once Wait took the output, so output from
	// forwarding that a runtime abandoned never changes a later result.
	frozen bool
}

// retain keeps data up to the capture limit until the output was taken.
func (c *capture) retain(stderr bool, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.frozen {
		return
	}

	retained := c.stdout.Len() + c.stderr.Len() + c.combined.Len()
	kept := data[:min(len(data), c.limit-retained)]
	c.exceeded = c.exceeded || len(kept) < len(data)

	switch {
	case c.mode == CaptureCombined:
		_, _ = c.combined.Write(kept)
	case stderr:
		_, _ = c.stderr.Write(kept)
	default:
		_, _ = c.stdout.Write(kept)
	}
}

// snapshot returns an independent copy of the captured output, and
// ErrCaptureLimit when output was cut off. The first call ends retention, so
// every call returns the same output.
func (c *capture) snapshot() (CapturedOutput, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.frozen = true

	output := CapturedOutput{
		Mode:     c.mode,
		Stdout:   bytes.Clone(c.stdout.Bytes()),
		Stderr:   bytes.Clone(c.stderr.Bytes()),
		Combined: bytes.Clone(c.combined.Bytes()),
	}
	if c.exceeded {
		return output, ErrCaptureLimit
	}

	return output, nil
}

// captureOptions routes both streams through capture writers, so the runtime
// only forwards output. It returns a nil capture when capture is disabled.
func captureOptions(options Options) (Options, *capture, error) {
	if options.Capture == CaptureNone {
		return options, nil, nil
	}
	if options.Capture > CaptureCombined {
		return options, nil, fmt.Errorf("cannot capture process output: invalid capture mode %d", options.Capture)
	}
	if options.CaptureLimit < 0 {
		return options, nil, fmt.Errorf("cannot capture process output: invalid capture limit %d", options.CaptureLimit)
	}

	output := &capture{
		mode:  options.Capture,
		limit: cmp.Or(options.CaptureLimit, DefaultCaptureLimit),
	}
	out := &callerWriter{
		writer: options.Stdout,
	}
	stdout := &captureWriter{
		capture: output,
		out:     out,
	}
	stderr := &captureWriter{
		capture: output,
		out:     out,
		stderr:  true,
	}

	switch {
	case !runtime.SameWriter(options.Stdout, options.Stderr):
		stderr.out = &callerWriter{
			writer: options.Stderr,
		}
	case options.Capture == CaptureCombined:
		// One writer for both streams lets the runtime keep their order.
		stderr = stdout
	}

	options.Stdout, options.Stderr = stdout, stderr

	return options, output, nil
}

// captureWriter retains one stream and forwards it to the caller's writer.
type captureWriter struct {
	capture *capture
	out     *callerWriter
	stderr  bool
}

// Write retains data before forwarding it and returns the forwarding result.
// Observed bytes are retained up to the capture limit, even if forwarding fails
// partway through. A blocked caller writer delays only the writes to it.
func (w *captureWriter) Write(data []byte) (int, error) {
	// Retaining under the caller writer's lock keeps the retained order equal
	// to the forwarded order when both streams share that writer.
	w.out.mu.Lock()
	defer w.out.mu.Unlock()

	w.capture.retain(w.stderr, data)
	if w.out.writer == nil {
		return len(data), nil
	}

	return w.out.writer.Write(data)
}

// callerWriter is a writer the caller supplied, which both streams may share.
// Its lock serializes writes to it. A nil writer discards the output.
type callerWriter struct {
	mu     sync.Mutex
	writer io.Writer
}
