package executor

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// captureLimit bounds the bytes retained across both streams of one command.
// It is a variable so tests can lower it.
var captureLimit = 128 << 20

// ErrCaptureLimit reports that a command wrote more output than is retained.
// The captured output is cut off at the limit. Forwarding is not affected.
var ErrCaptureLimit = errors.New("captured output exceeds the limit")

// capture retains output from both streams for one command invocation.
type capture struct {
	// mu guards the retained output only. Forwarding runs outside of it, so a
	// blocked caller writer cannot delay Wait.
	mu       sync.Mutex
	mode     CaptureMode
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	combined bytes.Buffer
	retained int
	exceeded bool
	// frozen ends retention once Wait took the output, so output from
	// forwarding that a runtime abandoned never changes a later result.
	frozen bool
}

// captureOptions routes both streams through capture writers, so the runtime
// only forwards output. It returns a nil capture when capture is disabled.
func captureOptions(options Options) (Options, *capture, error) {
	switch options.Capture {
	case CaptureNone:
		return options, nil, nil
	case CaptureSeparate, CaptureCombined:
	default:
		return options, nil, fmt.Errorf("cannot capture process output: invalid capture mode %d", options.Capture)
	}

	sameWriter := runtime.SameWriter(options.Stdout, options.Stderr)
	stdoutTarget := &forwarder{writer: options.Stdout}
	stderrTarget := stdoutTarget
	if !sameWriter {
		stderrTarget = &forwarder{writer: options.Stderr}
	}

	output := &capture{mode: options.Capture}
	stdout := &captureWriter{capture: output, target: stdoutTarget}
	stderr := &captureWriter{capture: output, target: stderrTarget, stderr: true}
	if options.Capture == CaptureCombined && sameWriter {
		// One writer for both streams lets the runtime keep their order.
		stderr = stdout
	}

	options.Stdout, options.Stderr = stdout, stderr

	return options, output, nil
}

// captureWriter retains one stream and forwards it to the caller's writer.
type captureWriter struct {
	capture *capture
	target  *forwarder
	stderr  bool
}

// Write retains data before forwarding it and returns the forwarding result.
// Observed bytes are retained up to the capture limit, even if forwarding fails
// partway through. A blocked target delays only the writes forwarded to it.
func (w *captureWriter) Write(data []byte) (int, error) {
	// Retaining under the target's lock keeps the retained order equal to the
	// forwarded order when both streams share a writer.
	w.target.mu.Lock()
	defer w.target.mu.Unlock()

	w.capture.retain(w.stderr, data)
	if w.target.writer == nil {
		return len(data), nil
	}

	return w.target.writer.Write(data)
}

// forwarder is a caller's writer, written one write at a time, because both
// streams can share it. A nil writer discards the output.
type forwarder struct {
	mu     sync.Mutex
	writer io.Writer
}

// retain keeps data up to the capture limit until the output was taken.
func (c *capture) retain(stderr bool, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.frozen {
		return
	}

	kept := data[:min(len(data), captureLimit-c.retained)]
	c.retained += len(kept)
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
