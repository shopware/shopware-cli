//go:build unix

package local

import (
	"errors"
	"os"
	"os/exec"
	goruntime "runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// killSweeps and killSweepInterval bound the repeated kill on macOS to 100 ms.
const (
	killSweeps        = 10
	killSweepInterval = 10 * time.Millisecond
)

// configureProcess starts the command as leader of its own process group, so
// termination also reaches the workers it starts.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

// terminateGroup asks the group to terminate and resumes stopped members, so
// they can handle the request.
func terminateGroup(leader *os.Process) error {
	if err := signalGroup(leader, syscall.SIGTERM); err != nil {
		return err
	}

	return signalGroup(leader, syscall.SIGCONT)
}

// killGroup forcefully terminates every member of the group.
func killGroup(leader *os.Process) error {
	if goruntime.GOOS != "darwin" {
		return signalGroup(leader, syscall.SIGKILL)
	}

	// macOS signals a group without blocking fork, so a child forked during the
	// kill joins the group unsignaled. SIGSTOP keeps members from starting new
	// forks. SIGKILL then repeats until no member is left that could still fork.
	if err := syscall.Kill(-leader.Pid, syscall.SIGSTOP); err != nil {
		return ignoreEmptyGroup(err)
	}

	for range killSweeps {
		if err := syscall.Kill(-leader.Pid, syscall.SIGKILL); err != nil {
			// An empty group ends the sweep.
			return ignoreEmptyGroup(err)
		}

		time.Sleep(killSweepInterval)
	}

	// The bound covers members stuck in the kernel. They die once they leave it.
	return nil
}

// signalGroup signals the group led by leader. The group ID can be reused only
// once the leader is reaped and no member is left, so a late signal can in
// theory reach an unrelated group.
func signalGroup(leader *os.Process, sig syscall.Signal) error {
	return ignoreEmptyGroup(syscall.Kill(-leader.Pid, sig))
}

// ignoreEmptyGroup drops the error that reports a group without a live member,
// because such a group has nothing left to stop.
func ignoreEmptyGroup(err error) error {
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}

	// macOS reports EPERM instead of ESRCH while the group only holds zombies,
	// for example its exited leader before it is reaped. This also hides a real
	// permission failure for a member that changed its user.
	if goruntime.GOOS == "darwin" && errors.Is(err, syscall.EPERM) {
		return nil
	}

	return err
}

// terminationSignal returns the name of the signal that ended the process, for
// example SIGKILL. It is empty when the process exited on its own or the signal
// has no name.
func terminationSignal(state *os.ProcessState) string {
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return ""
	}

	return unix.SignalName(status.Signal())
}
