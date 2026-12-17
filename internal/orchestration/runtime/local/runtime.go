// Package local executes non-interactive commands on the host operating system.
package local

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/mattn/go-isatty"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/logging"
)

// waitDelay bounds how long input and output are still forwarded after the
// command exited. A normal run never waits, because what is pending after exit
// is at most one pipe buffer. The bound is generous so a stalled CLI process,
// for example on a throttled CI runner, does not discard output of a successful
// run. It is a variable so tests can replace it.
var waitDelay = 5 * time.Second

// isTerminal reports whether file is a terminal. Only character devices are
// asked for their descriptor, because Fd can change a file's blocking mode.
// It is a variable so tests can replace it.
var isTerminal = func(file *os.File) bool {
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}

	return isatty.IsTerminal(file.Fd())
}

// Runtime starts local processes without shell parsing. It supports concurrent
// starts. Terminal allocation is unsupported. It runs on Linux and macOS.
// Windows users run the CLI in WSL2.
type Runtime struct{}

// New constructs a local runtime.
func New() *Runtime {
	return &Runtime{}
}

// Start launches a command in its own process group and reaps it in the
// background. Cancellation, Stop and Kill reach the whole group until the
// command has exited and its output is forwarded. Cancellation asks the group
// to terminate. It kills what is left of the group once the command has ended,
// and the whole group after the grace period of options.
//
// The group runs in the background of the terminal, so a terminal as input is
// rejected with ErrUnsupported. A tool that opens the terminal itself is
// stopped by job control, and Wait then blocks until the context is canceled.
//
// Caller-owned streams are never closed, and a blocked reader or writer delays
// completion. Output still pending five seconds after exit is discarded and
// reported as runtime.ErrOutputDiscarded.
func (*Runtime) Start(ctx context.Context, command runtime.Command, options runtime.Options) (runtime.Process, error) {
	if options.TTY {
		return nil, fmt.Errorf("cannot start local command with a terminal: %w", runtime.ErrUnsupported)
	}
	if file, ok := options.Stdin.(*os.File); ok && isTerminal(file) {
		return nil, fmt.Errorf("cannot start local command with terminal input: %w", runtime.ErrUnsupported)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("cannot start local command: %w", err)
	}

	// The context is not passed to exec. The runtime watches it itself and
	// terminates the whole process group on cancellation. It keeps watching
	// until the output is forwarded, because a child process can hold the
	// output open after the command has exited. exec would kill only the
	// command and ignore the context after its exit.
	//
	// Bare names are looked up in the CLI's PATH, not in Env.
	cmd := exec.Command(command.Name, command.Args...) //nolint:noctx
	cmd.Dir = command.Dir
	cmd.Stdin = options.Stdin
	// Dir also sets PWD, unless Env sets it.
	cmd.Env = cmd.Environ()
	for key, value := range command.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}

	// A Stdin reader still blocked five seconds after a successful exit is
	// reported as exec.ErrWaitDelay once its Read returns.
	cmd.WaitDelay = waitDelay
	configureProcess(cmd)

	p := &process{cmd: cmd, grace: options.EffectiveGracePeriod(), done: make(chan struct{})}

	var err error
	if cmd.Stdout, err = p.output.add("stdout", options.Stdout); err != nil {
		return nil, err
	}

	if runtime.SameWriter(options.Stdout, options.Stderr) {
		// One pipe keeps the order of writes across both streams.
		cmd.Stderr = cmd.Stdout
	} else if cmd.Stderr, err = p.output.add("stderr", options.Stderr); err != nil {
		p.output.close()
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		p.output.close()
		return nil, fmt.Errorf("cannot start %q: %w", command.Name, err)
	}

	p.started = time.Now()
	p.logger = logging.FromContext(ctx).With("runtime", "local", "pid", cmd.Process.Pid)
	// The environment is left out because it can hold credentials.
	p.logger.Debugw("Started local command", "event", "process_started",
		"executable", command.Name, "directory", command.Dir, "arguments", command.Args)

	p.output.start()
	go p.reap(ctx, context.AfterFunc(ctx, func() { p.terminateOnCancel(ctx) }))

	return p, nil
}
