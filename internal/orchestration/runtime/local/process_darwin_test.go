package local

import (
	"errors"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// macOS reports EPERM for a process group that only holds its exited, not yet
// reaped leader. Linux does not, so this guard only runs on macOS.
func TestSignalingExitedUnreapedGroupIsNotAnError(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "exit 0")
	configureProcess(cmd)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Wait() })

	require.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(-cmd.Process.Pid, 0), syscall.EPERM)
	}, 5*time.Second, time.Millisecond, "the leader did not exit")

	assert.NoError(t, terminateGroup(cmd.Process))
	assert.NoError(t, killGroup(cmd.Process))
}
