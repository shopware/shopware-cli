package docker

import (
	"testing"
	"time"
)

// SetSignalAttempts changes how often a refused signal is sent again for the
// duration of a test.
func SetSignalAttempts(t *testing.T, attempts int) {
	t.Helper()

	previous := signalAttempts
	signalAttempts = attempts
	t.Cleanup(func() { signalAttempts = previous })
}

// SetEngineTimeout changes the time limit of engine calls that ignore
// cancellation for the duration of a test.
func SetEngineTimeout(t *testing.T, limit time.Duration) {
	t.Helper()

	previous := engineTimeout
	engineTimeout = limit
	t.Cleanup(func() { engineTimeout = previous })
}

// ResetOrphanSweep lets the next created container remove leftovers again, as
// the first one of a CLI process does.
func ResetOrphanSweep(t *testing.T) {
	t.Helper()

	orphansRemoved.Store(false)
	t.Cleanup(func() { orphansRemoved.Store(false) })
}
