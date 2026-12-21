package executor

import (
	"io"
	"time"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// Options configures process input, output, terminal handling and capture.
// It mirrors runtime.Options and adds Capture, which the executor implements.
type Options struct {
	// Stdin supplies input, as runtime.Options.Stdin does.
	Stdin io.Reader
	// Stdout receives standard output, as runtime.Options.Stdout does.
	Stdout io.Writer
	// Stderr receives standard error, as runtime.Options.Stderr does.
	Stderr io.Writer
	// TTY requests terminal allocation, as runtime.Options.TTY does.
	TTY bool
	// GracePeriod bounds graceful termination after cancellation, as
	// runtime.Options.GracePeriod does.
	GracePeriod time.Duration
	// Capture selects the output retained in Result.Output.
	Capture CaptureMode
	// CaptureLimit bounds the bytes retained across both streams combined. Zero
	// means [DefaultCaptureLimit]. Output beyond the limit is still forwarded,
	// and Wait reports [ErrCaptureLimit].
	CaptureLimit int
}

// runtimeOptions returns the options the runtime receives.
func (o Options) runtimeOptions() runtime.Options {
	return runtime.Options{
		Stdin:       o.Stdin,
		Stdout:      o.Stdout,
		Stderr:      o.Stderr,
		TTY:         o.TTY,
		GracePeriod: o.GracePeriod,
	}
}

// CaptureMode selects which process output the executor retains.
type CaptureMode uint8

const (
	// CaptureNone disables output retention.
	CaptureNone CaptureMode = iota
	// CaptureSeparate retains standard output and standard error separately.
	CaptureSeparate
	// CaptureCombined merges both streams. The write order is exact when both
	// streams use the same writer or none. Otherwise it is approximate.
	CaptureCombined
)

// Result adds the captured output to the runtime's result. The runtime result
// is embedded, so its fields are read directly and a runtime layered on an
// executor command can return it unchanged.
type Result struct {
	runtime.Result
	// Output contains the output retained according to Options.Capture.
	Output CapturedOutput
}

// CapturedOutput retains process output according to its capture mode.
type CapturedOutput struct {
	// Mode identifies the capture mode used for execution.
	Mode CaptureMode
	// Stdout contains standard output in separate mode.
	Stdout []byte
	// Stderr contains standard error in separate mode.
	Stderr []byte
	// Combined contains both streams in combined mode, see CaptureCombined.
	Combined []byte
}
