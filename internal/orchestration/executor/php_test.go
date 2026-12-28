package executor_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

func TestPHPCommandsUseExecutorDefaults(t *testing.T) {
	php := executor.New(runtimeFunc(nil)).WithDir("/workspace").WithEnv(map[string]string{"BASE": "base"}).PHP()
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
			command:  php.Command("-v"),
			name:     "php",
			wantArgs: []string{"-v"},
		},
		{
			command:  php.Composer("install"),
			name:     "composer",
			wantArgs: []string{"install"},
		},
	} {
		want := defaults
		want.Name, want.Args = tt.name, tt.wantArgs
		assert.Equal(t, want, tt.command.Description())
	}
}

func TestPHPVersionReadsTheBanner(t *testing.T) {
	for _, tt := range []struct {
		name   string
		stdout string
		want   string
	}{
		{
			name:   "release build",
			stdout: "PHP 8.3.6 (cli) (built: Apr 11 2024 20:23:38) (NTS)\nCopyright (c) The PHP Group\n",
			want:   "8.3.6",
		},
		{
			name:   "distribution suffix",
			stdout: "PHP 8.3.6-1ubuntu1 (cli)\n",
			want:   "8.3.6",
		},
		{
			name:   "after startup warnings",
			stdout: "PHP Warning:  Module \"redis\" is already loaded in Unknown on line 0\nPHP 8.2.0 (cli)\n",
			want:   "8.2.0",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var commands []runtime.Command

			installed, err := executor.New(versionOutput(&commands, tt.stdout)).PHP().Version(t.Context())

			require.NoError(t, err)
			assert.Equal(t, tt.want, installed.String())
			assert.Equal(t, []runtime.Command{{
				Name: "php",
				Args: []string{"-v"},
			}}, commands)
		})
	}
}

func TestPHPVersionRejectsUnexpectedOutput(t *testing.T) {
	var commands []runtime.Command

	_, err := executor.New(versionOutput(&commands, "PHP x.y (cli)")).PHP().Version(t.Context())

	assert.ErrorContains(t, err, "PHP x.y (cli)")
}
