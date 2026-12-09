//go:build !executionv2

package cmd

import (
	"os"
	"syscall"
)

// cancelSignals returns the signals that cancel the running command. A build
// with the executionv2 tag also cancels on a terminal hangup, which commands
// of the execution runtime need. The tag goes away with their first consumer.
func cancelSignals() []os.Signal {
	return []os.Signal{syscall.SIGINT, syscall.SIGTERM}
}
