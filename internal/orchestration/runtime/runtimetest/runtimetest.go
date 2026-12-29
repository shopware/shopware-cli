// Package runtimetest provides a runtime for tests that answers commands from
// a Go function instead of starting a process.
package runtimetest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"sync"
	"testing"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// Reply is the outcome a test gives a command.
type Reply struct {
	Stdout, Stderr string
	ExitCode       int
	// StartErr fails Start before the command runs.
	StartErr error
	// Err is returned from Wait as a runtime failure.
	Err error
}

// Runtime answers commands from a handler and records them in start order.
// With New, the handler runs to completion inside Start, so a command cannot
// be observed while it runs. With NewStream, tests can handle interactive
// stdin/stdout streams, blocking, and cancellation directly.
type Runtime struct {
	// Executables limits the commands that can start, like the tools on PATH.
	// Any other name fails to start with exec.ErrNotFound. Empty allows all.
	Executables []string

	handle func(runtime.Command) Reply
	stream func(context.Context, runtime.Command, runtime.Options) (runtime.Process, error)

	mu       sync.Mutex
	commands []runtime.Command
}

// New returns a runtime that answers every command with handle. The handler
// stands in for the command, so it may also write the files the command
// would write. It can run on any goroutine and must be safe for concurrent
// use when the code under test starts commands concurrently.
func New(handle func(runtime.Command) Reply) *Runtime {
	return &Runtime{handle: handle}
}

// NewStream returns a runtime that delegates each started command to handle
// with its context and I/O streams. Commands are still recorded in start order
// and checked against Executables and ctx.Err().
func NewStream(handle func(context.Context, runtime.Command, runtime.Options) (runtime.Process, error)) *Runtime {
	return &Runtime{stream: handle}
}

// Start records the command and answers it. A done context starts nothing.
// Wait reports a stream that rejected the output.
// With New, input and the terminal request in options are ignored.
func (r *Runtime) Start(ctx context.Context, command runtime.Command, options runtime.Options) (runtime.Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(r.Executables) > 0 && !slices.Contains(r.Executables, command.Name) {
		return nil, fmt.Errorf("cannot start %s: %w", command.Name, exec.ErrNotFound)
	}

	command.Args = slices.Clone(command.Args)
	command.Env = maps.Clone(command.Env)

	r.mu.Lock()
	r.commands = append(r.commands, command)
	r.mu.Unlock()

	if r.stream != nil {
		return r.stream(ctx, command, options)
	}

	reply := r.handle(command)
	if reply.StartErr != nil {
		return nil, reply.StartErr
	}
	return process{
		exitCode: reply.ExitCode,
		err:      errors.Join(reply.Err, forward(options.Stdout, reply.Stdout), forward(options.Stderr, reply.Stderr)),
	}, nil
}

// forward writes output to the stream of the caller, if there is one. Like a
// real runtime, it leaves the stream untouched when there is no output.
func forward(stream io.Writer, output string) error {
	if stream == nil || output == "" {
		return nil
	}
	_, err := io.WriteString(stream, output)
	return err
}

// Started returns the commands started with the given executable name.
func (r *Runtime) Started(name string) []runtime.Command {
	r.mu.Lock()
	defer r.mu.Unlock()

	var commands []runtime.Command
	for _, command := range r.commands {
		if command.Name == name {
			commands = append(commands, command)
		}
	}
	return commands
}

// Only returns the single command started with the given executable name and
// fails the test when there is none or more than one.
func (r *Runtime) Only(tb testing.TB, name string) runtime.Command {
	tb.Helper()
	commands := r.Started(name)
	if len(commands) != 1 {
		tb.Fatalf("expected one command started as %s, got %d", name, len(commands))
	}
	return commands[0]
}

// NewProcess returns a runtime.Process whose Wait invokes wait.
// Stop and Kill are no-ops.
func NewProcess(wait func() (runtime.Result, error)) runtime.Process {
        return funcProcess{wait: sync.OnceValues(wait)}
}

type funcProcess struct {
	wait func() (runtime.Result, error)
}

func (p funcProcess) Wait() (runtime.Result, error) { return p.wait() }
func (funcProcess) Stop(context.Context) error      { return nil }
func (funcProcess) Kill(context.Context) error      { return nil }

type process struct {
	exitCode int
	err      error
}

func (p process) Wait() (runtime.Result, error) {
	return runtime.Result{ExitCode: p.exitCode}, p.err
}

func (process) Stop(context.Context) error { return nil }

func (process) Kill(context.Context) error { return nil }
