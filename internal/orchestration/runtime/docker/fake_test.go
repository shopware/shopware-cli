package docker_test

import (
	"context"
	"io"
	"regexp"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
)

const containerID = "0123456789abcdef"

// killAtOnce are the options of a command that a test cancels only to clean
// up. The fake command never ends by itself, so it gets no grace period.
var killAtOnce = runtime.Options{GracePeriod: -1}

// clientCall is one invocation of the engine client.
type clientCall struct {
	name      string
	args      []string
	input     string
	cancelled bool // Whether its context ended before the call returned.
}

// reply scripts the engine client's answer to one subcommand.
type reply struct {
	stdout, stderr string
	exitCode       int
	startErr       error
	// block keeps the client running until its context ends.
	block bool
}

// fakeHost is a host runtime that answers engine client calls from a script
// keyed by subcommand. Unscripted subcommands succeed like a healthy engine
// that has the image and runs the command to a successful exit.
type fakeHost struct {
	mu      sync.Mutex
	calls   []clientCall
	replies map[string]reply
	// sequences answers repeated calls of a subcommand in order. Its last
	// reply repeats. It wins over replies.
	sequences map[string][]reply
	// onCall runs when the client is called with a subcommand.
	onCall map[string]func()
	// onStateRead runs when a signal reads the state of the container.
	onStateRead func()
	// commandEnded ends a blocking client when it is closed, as a command
	// that ends by itself does.
	commandEnded chan struct{}
}

func (h *fakeHost) Start(ctx context.Context, cmd runtime.Command, options runtime.Options) (runtime.Process, error) {
	call := clientCall{name: cmd.Name, args: slices.Clone(cmd.Args)}
	if options.Stdin != nil && cmd.Args[0] == "create" {
		input, _ := io.ReadAll(options.Stdin)
		call.input = string(input)
	}

	// A real host refuses to start a client whose context is done.
	refused := ctx.Err()

	h.mu.Lock()
	index := len(h.calls)
	h.calls = append(h.calls, call)
	answer, scripted := h.replies[cmd.Args[0]]
	if sequence := h.sequences[cmd.Args[0]]; len(sequence) > 0 {
		answer, scripted = sequence[0], true
		if len(sequence) > 1 {
			h.sequences[cmd.Args[0]] = sequence[1:]
		}
	}
	h.mu.Unlock()

	if hook := h.onCall[cmd.Args[0]]; hook != nil {
		hook()
	}

	if h.onStateRead != nil && slices.Contains(cmd.Args, "{{.State.Status}}") {
		h.onStateRead()
	}

	h.mu.Lock()
	h.calls[index].cancelled = ctx.Err() != nil
	h.mu.Unlock()

	if refused != nil {
		return nil, refused
	}

	if !scripted {
		switch cmd.Args[0] {
		case "create":
			answer.stdout = containerID + "\n"
		case "inspect":
			answer.stdout = "exited|0|\n"
		}
	}

	if answer.startErr != nil {
		return nil, answer.startErr
	}

	if options.Stdout != nil {
		_, _ = io.WriteString(options.Stdout, answer.stdout)
	}
	if options.Stderr != nil {
		_, _ = io.WriteString(options.Stderr, answer.stderr)
	}

	return &clientProcess{ctx: ctx, answer: answer, ended: h.commandEnded, killed: make(chan struct{})}, nil
}

func (h *fakeHost) called(subcommand string) []clientCall {
	h.mu.Lock()
	defer h.mu.Unlock()

	var matching []clientCall
	for _, call := range h.calls {
		if call.args[0] == subcommand {
			matching = append(matching, call)
		}
	}

	return matching
}

type clientProcess struct {
	ctx    context.Context //nolint:containedctx // The fake client ends with its start context.
	answer reply
	ended  <-chan struct{}
	killed chan struct{}
	once   sync.Once
}

func (p *clientProcess) Wait() (runtime.Result, error) {
	if p.answer.block {
		select {
		case <-p.ctx.Done():
			return runtime.Result{ExitCode: -1}, p.ctx.Err()
		case <-p.ended:
			return runtime.Result{}, nil
		case <-p.killed:
			return runtime.Result{ExitCode: -1, Signal: "SIGKILL"}, nil
		}
	}

	return runtime.Result{ExitCode: p.answer.exitCode}, nil
}

func (*clientProcess) Stop(context.Context) error { return nil }

// Kill sends nothing when its context is done, as the contract demands.
func (p *clientProcess) Kill(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	p.once.Do(func() { close(p.killed) })

	return nil
}

var generatedName = regexp.MustCompile(`^shopware-cli-run-[0-9a-f]{16}$`)

// withoutName checks the generated container name of a create call and returns
// the remaining arguments.
func withoutName(t *testing.T, args []string) []string {
	t.Helper()

	at := slices.Index(args, "--name")
	require.GreaterOrEqual(t, at, 0)
	require.Regexp(t, generatedName, args[at+1])

	return slices.Concat(args[:at], args[at+2:])
}

// nameOf returns the name a create call gave its container.
func nameOf(args []string) string {
	return args[slices.Index(args, "--name")+1]
}

// reapAtEnd ends a command that still runs when its test finishes and waits
// until its container was removed, so nothing of it runs into the next test.
func reapAtEnd(t *testing.T, cancel context.CancelFunc, process runtime.Process) {
	t.Helper()

	t.Cleanup(func() {
		cancel()

		_, _ = process.Wait()
	})
}

func run(t *testing.T, host *fakeHost, options docker.Options, cmd runtime.Command, streams runtime.Options) (runtime.Result, error) {
	t.Helper()

	process, err := docker.New(host, options).Start(t.Context(), cmd, streams)
	require.NoError(t, err)

	return process.Wait()
}
