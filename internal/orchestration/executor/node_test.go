package executor_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

func TestNodeCommandsUseExecutorDefaults(t *testing.T) {
	node := executor.New(runtimeFunc(nil)).WithDir("/workspace").WithEnv(map[string]string{"BASE": "base"}).Node()
	defaults := runtime.Command{
		Dir: "/workspace",
		Env: map[string]string{"BASE": "base"},
	}

	for _, tt := range []struct {
		command  *executor.Command
		name     string
		wantArgs []string
	}{
		{
			command:  node.Command("script.js"),
			name:     "node",
			wantArgs: []string{"script.js"},
		},
		{
			command:  node.NPM("ci"),
			name:     "npm",
			wantArgs: []string{"ci"},
		},
	} {
		want := defaults
		want.Name, want.Args = tt.name, tt.wantArgs
		assert.Equal(t, want, tt.command.Description())
	}
}

func TestNodeVersionReadsTheVersion(t *testing.T) {
	for _, tt := range []struct {
		name   string
		stdout string
		want   string
	}{
		{
			name:   "release build",
			stdout: "v20.11.1\n",
			want:   "20.11.1",
		},
		{
			name:   "nightly build",
			stdout: "v23.0.0-nightly20240612a1b2c3d4e5\n",
			want:   "23.0.0",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var commands []runtime.Command

			installed, err := executor.New(versionOutput(&commands, tt.stdout)).Node().Version(t.Context())

			require.NoError(t, err)
			assert.Equal(t, tt.want, installed.String())
			assert.Equal(t, []runtime.Command{{
				Name: "node",
				Args: []string{"-v"},
			}}, commands)
		})
	}
}

func TestNodeVersionRejectsUnexpectedOutput(t *testing.T) {
	for _, tt := range []struct {
		name   string
		stdout string
	}{
		{
			name:   "unknown output",
			stdout: "unknown",
		},
		{
			name: "no output",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var commands []runtime.Command

			_, err := executor.New(versionOutput(&commands, tt.stdout)).Node().Version(t.Context())

			require.Error(t, err)
			assert.ErrorContains(t, err, tt.stdout)
		})
	}
}
