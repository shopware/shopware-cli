package local

import (
	"os"
	"testing"
	"time"
)

// SetTerminalDetection replaces terminal detection until the calling test ends.
func SetTerminalDetection(t *testing.T, detect func(*os.File) bool) {
	t.Helper()

	previous := isTerminal
	t.Cleanup(func() { isTerminal = previous })
	isTerminal = detect
}

// SetWaitDelay replaces the wait delay until the calling test ends.
func SetWaitDelay(t *testing.T, delay time.Duration) {
	t.Helper()

	previous := waitDelay
	t.Cleanup(func() { waitDelay = previous })
	waitDelay = delay
}
