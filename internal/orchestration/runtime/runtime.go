// Package runtime defines command execution contracts for target environments.
package runtime

import (
	"context"
	"io"
	"time"
)

// Command describes a process without implicit shell parsing or path rewriting.
type Command struct {
	// Name identifies the executable in the target environment.
	Name string
	// Args contains the arguments passed to the executable.
	Args []string
	// Dir is the working directory in the target environment.
	Dir string
	// Env overrides environment values in the target environment.
	Env map[string]string
}

// Runtime starts commands in a target environment. Implementations must support
// concurrent starts and must not modify the supplied command or options.
type Runtime interface {
	// Start returns a process once started, or a nil process and an error.
	// Its context controls execution lifetime. Cancellation requests graceful
	// termination, and forceful termination when the process has not ended
	// after the grace period of its options. The runtime reaps the process
	// even if Wait is never called.
	// Runtimes only forward streams. Retaining output belongs to the caller,
	// such as the executor.
	Start(context.Context, Command, Options) (Process, error)
}

// DefaultGracePeriod is how long a cancelled process gets to end by itself
// before a runtime terminates it forcefully, unless its options say otherwise.
const DefaultGracePeriod = 5 * time.Second

// Options configures process input, output, terminal handling and termination.
type Options struct {
	// Stdin supplies input. Nil means no input. The caller must unblock a reader
	// that remains blocked after the process exits.
	Stdin io.Reader
	// Stdout receives standard output. Nil discards streamed output.
	Stdout io.Writer
	// Stderr receives standard error. Nil discards streamed output.
	Stderr io.Writer
	// TTY requests terminal allocation. Unsupported settings return ErrUnsupported.
	TTY bool
	// GracePeriod is how long a cancelled process gets to end by itself
	// before it is terminated forcefully. Zero means DefaultGracePeriod. A
	// negative value terminates the process forcefully at once.
	GracePeriod time.Duration
}

// EffectiveGracePeriod returns the grace period a runtime applies. It is zero
// when the process is terminated forcefully at once.
func (o Options) EffectiveGracePeriod() time.Duration {
	switch {
	case o.GracePeriod < 0:
		return 0
	case o.GracePeriod == 0:
		return DefaultGracePeriod
	default:
		return o.GracePeriod
	}
}

// SameWriter reports whether stdout and stderr use one writer, so a runtime can
// forward both through one stream and keep their order. Writers that cannot be
// compared count as different, as in os/exec.
func SameWriter(stdout, stderr io.Writer) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()

	return stdout == stderr
}

// Process observes completion and requests termination of a started command.
// Its methods may be called concurrently.
type Process interface {
	// Wait blocks until the process has exited and output forwarding and
	// cleanup are done. Repeated or concurrent calls observe the same outcome.
	// Each result owns its usage data.
	// The error reports only the runtime's own failures, such as forwarding,
	// cleanup or cancellation. If the context ends before the runtime observed
	// completion, the error wraps the context's error, also when the workload
	// then exited successfully. The workload's exit is reported only through
	// Result.ExitCode, which is -1 when terminated without an exit code or when
	// the status is unknown. On error, the result still contains all available
	// data.
	// Caller-owned streams must remain usable until completion. Blocked output
	// writes delay completion. Output still pending after the command exited,
	// for example held open by a background process, may be discarded and
	// reported as ErrOutputDiscarded.
	Wait() (Result, error)
	// Stop requests graceful termination without waiting for exit. There is no
	// automatic escalation. After completion it sends nothing and returns nil,
	// whatever the context. Before completion, a canceled context prevents
	// sending the request. Its context bounds communication with the runtime,
	// not process lifetime. Unsupported termination returns ErrUnsupported. Use
	// Wait to observe exit.
	Stop(context.Context) error
	// Kill requests forceful termination without waiting for exit. After
	// completion it sends nothing and returns nil, whatever the context. Before
	// completion, a canceled context prevents sending the request. Its context
	// bounds communication, not process lifetime. Unsupported termination
	// returns ErrUnsupported. Use Wait to observe exit and cleanup.
	Kill(context.Context) error
}

// Result contains available workload data, including when execution returns an error.
type Result struct {
	// ExitCode is the workload's exit code, or -1 when unknown. Implementations
	// must set -1 explicitly when status is unavailable, because the zero value means 0.
	ExitCode int
	// Signal is the name of the signal that ended the workload, for example
	// SIGKILL. It is empty when the workload was not ended by a signal or when
	// that is unknown.
	Signal string
	// Usage describes workload resource use. Nil means unavailable.
	Usage *ResourceUsage
}

// ResourceUsage contains measurements for the executed workload.
// It excludes the Docker or SSH client used to launch or communicate with it.
type ResourceUsage struct {
	// CPUTime is the workload's accumulated CPU time.
	CPUTime time.Duration
}
