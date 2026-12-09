//go:build executionv2

package cmd

import (
	"os"
	"os/signal"
	"syscall"
)

// cancelSignals returns the signals that cancel the running command. Commands
// run in their own process group, so the CLI has to pass a terminal hangup on
// itself. An ignored SIGHUP, as under nohup, stays ignored.
func cancelSignals() []os.Signal {
	signals := []os.Signal{syscall.SIGINT, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}

	return signals
}
