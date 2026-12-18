package runtime

import (
	"errors"
	"fmt"
)

// ErrUnsupported reports a capability or setting the runtime cannot provide.
var ErrUnsupported = errors.New("unsupported runtime capability")

// ErrOutputDiscarded reports that a runtime gave up forwarding the remaining
// output after the command exited, so output may have been lost.
var ErrOutputDiscarded = errors.New("output was discarded")

// ExitError reports an unsuccessful workload exit. The executor returns it only
// when neither the runtime nor the executor failed, so an error is either an
// ExitError or such a failure. A consumer applies its own exit-code policy.
type ExitError struct {
	// Code is the workload exit code, or -1 when terminated without an exit code.
	Code int
	// Signal is the name of the signal that ended the workload, for example
	// SIGKILL. It is empty when the workload was not ended by a signal or when
	// that is unknown.
	Signal string
}

// Error describes the workload's unsuccessful exit by its signal or exit code.
func (e *ExitError) Error() string {
	if e.Signal != "" {
		return fmt.Sprintf("process was terminated by signal %q", e.Signal)
	}

	if e.Code < 0 {
		return "process was terminated without an exit code"
	}

	return fmt.Sprintf("process exited with code %d", e.Code)
}
