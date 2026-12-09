package executor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
)

type runtimeFunc func(context.Context, runtime.Command, runtime.Options) (runtime.Process, error)

func (f runtimeFunc) Start(
	ctx context.Context,
	cmd runtime.Command,
	opts runtime.Options,
) (runtime.Process, error) {
	return f(ctx, cmd, opts)
}

type completedProcess struct {
	result runtime.Result
	err    error
}

func (p completedProcess) Wait() (runtime.Result, error) { return p.result, p.err }
func (completedProcess) Stop(context.Context) error      { return nil }
func (completedProcess) Kill(context.Context) error      { return nil }

func TestCommandCopiesDefaultsAndInputs(t *testing.T) {
	var commands []runtime.Command
	target := runtimeFunc(func(
		_ context.Context,
		cmd runtime.Command,
		_ runtime.Options,
	) (runtime.Process, error) {
		commands = append(commands, cmd)
		return completedProcess{}, nil
	})

	env := map[string]string{"BASE": "base"}
	runner := executor.New(target).WithDir("/root").WithEnv(env)
	env["BASE"] = "changed"
	args := []string{"argument with spaces", "$(literal)"}
	base := runner.Command("tool", args...)
	args[0] = "changed"
	overrides := map[string]string{"EXTRA": "extra"}
	derived := base.WithDir("/other").WithEnv(overrides)
	overrides["EXTRA"] = "changed"
	otherRunner := runner.WithDir("/third").WithEnv(map[string]string{"BASE": "override"})

	for _, cmd := range []*executor.Command{base, derived, otherRunner.Command("other"), base} {
		_, err := cmd.Run(t.Context(), executor.Options{})
		require.NoError(t, err)
	}

	require.Len(t, commands, 4)
	wantFirst := runtime.Command{
		Name: "tool",
		Args: []string{"argument with spaces", "$(literal)"},
		Dir:  "/root",
		Env:  map[string]string{"BASE": "base"},
	}
	assert.Equal(t, wantFirst, commands[0])
	assert.Equal(t, "/other", commands[1].Dir)
	assert.Equal(t, map[string]string{"BASE": "base", "EXTRA": "extra"}, commands[1].Env)
	assert.Equal(t, map[string]string{"BASE": "override"}, commands[2].Env)
	assert.Equal(t, "/third", commands[2].Dir)
	assert.Equal(t, commands[0], commands[3])
}

func TestExecutorOnAnotherRuntimeKeepsItsDefaults(t *testing.T) {
	first := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })
	second := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })
	base := executor.New(first).WithDir("/workspace").WithEnv(map[string]string{"BASE": "base"})

	_, err := base.WithRuntime(second).Command("node", "--version").Run(t.Context(), executor.Options{})
	require.NoError(t, err)

	_, err = base.Command("php", "--version").Run(t.Context(), executor.Options{})
	require.NoError(t, err)

	moved := second.Only(t, "node")
	assert.Equal(t, "/workspace", moved.Dir)
	assert.Equal(t, map[string]string{"BASE": "base"}, moved.Env)
	assert.Empty(t, first.Started("node"))
	assert.Len(t, first.Started("php"), 1, "the original keeps its runtime")
}

func TestEnvironmentCanBeDroppedAndReplaced(t *testing.T) {
	target := runtimetest.New(func(runtime.Command) runtimetest.Reply { return runtimetest.Reply{} })
	base := executor.New(target).WithEnv(map[string]string{"BASE": "base"})
	command := base.Command("first").WithEnv(map[string]string{"EXTRA": "extra"})

	for _, cmd := range []*executor.Command{
		base.WithoutEnv().WithEnv(map[string]string{"ONLY": "only"}).Command("replaced"),
		command.WithoutEnv(),
		command.WithoutEnv().WithEnv(map[string]string{"ONLY": "only"}),
		command,
	} {
		_, err := cmd.Run(t.Context(), executor.Options{})
		require.NoError(t, err)
	}

	assert.Equal(t, map[string]string{"ONLY": "only"}, target.Only(t, "replaced").Env)

	first := target.Started("first")
	require.Len(t, first, 3)
	assert.Empty(t, first[0].Env)
	assert.Equal(t, map[string]string{"ONLY": "only"}, first[1].Env)
	assert.Equal(t, map[string]string{"BASE": "base", "EXTRA": "extra"}, first[2].Env, "the original keeps its environment")
}
