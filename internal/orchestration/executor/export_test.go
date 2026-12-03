package executor

import (
	"testing"
	"time"
)

var ErrVersionProbeTimeout = errVersionProbeTimeout

// SetVersionProbeTimeout shortens the version probe timeout for one test.
func SetVersionProbeTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()

	previous := versionProbeTimeout
	t.Cleanup(func() { versionProbeTimeout = previous })
	versionProbeTimeout = timeout
}
