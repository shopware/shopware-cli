package executor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeRecordingDocker installs a docker stub on PATH that records every
// argument it is invoked with, one per line, into argsFile.
func writeRecordingDocker(t *testing.T, argsFile string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("fake docker binary requires a POSIX shell")
	}

	shPath, err := exec.LookPath("sh")
	require.NoError(t, err)

	script := fmt.Sprintf("#!%s\nprintf '%%s\\n' \"$@\" > %q\n", shPath, argsFile)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755))
	t.Setenv("PATH", dir)
}

// recordedArgs reads the arguments captured by writeRecordingDocker.
func recordedArgs(t *testing.T, argsFile string) []string {
	t.Helper()

	data, err := os.ReadFile(argsFile)
	require.NoError(t, err)

	var args []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			args = append(args, line)
		}
	}

	return args
}

func TestDockerExecutorOmitsTWhenTTYRequested(t *testing.T) {
	ctx, cancel := context.WithCancel(WithTTY(t.Context()))
	t.Cleanup(cancel)
	exec := &DockerExecutor{
		projectRoot: "/project",
	}

	for _, p := range []*Process{
		exec.ConsoleCommand(ctx, "cache:clear"),
		exec.ComposerCommand(ctx, "install"),
		exec.PHPCommand(ctx, "-v"),
		exec.NPMCommand(ctx, "run", "dev"),
	} {
		assert.NotContains(t, p.Cmd.Args, "-T", "WithTTY compose exec must allocate a TTY: %v", p.Cmd.Args)
	}
}

func TestDockerExecutorPassesTByDefault(t *testing.T) {
	exec := &DockerExecutor{
		projectRoot: "/project",
	}

	for _, p := range []*Process{
		exec.ConsoleCommand(t.Context(), "cache:clear"),
		exec.ComposerCommand(t.Context(), "install"),
		exec.PHPCommand(t.Context(), "-v"),
		exec.NPMCommand(t.Context(), "run", "dev"),
	} {
		assert.Contains(t, p.Cmd.Args, "-T", "compose exec must disable TTY unless WithTTY: %v", p.Cmd.Args)
	}
}

func TestDockerStopEnvironment(t *testing.T) {
	tests := []struct {
		name        string
		opts        StopOptions
		projectName string
		want        []string
	}{
		{
			name: "plain down",
			opts: StopOptions{},
			want: []string{"compose", "down"},
		},
		{
			name: "down removes volumes",
			opts: StopOptions{
				RemoveVolumes: true,
			},
			want: []string{"compose", "down", "--volumes"},
		},
		{
			name:        "pinned project keeps -p before down",
			projectName: "sw-shop-abc123",
			opts:        StopOptions{},
			want:        []string{"compose", "-p", "sw-shop-abc123", "down"},
		},
		{
			name:        "pinned project with volumes",
			projectName: "sw-shop-abc123",
			opts: StopOptions{
				RemoveVolumes: true,
			},
			want: []string{"compose", "-p", "sw-shop-abc123", "down", "--volumes"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			argsFile := filepath.Join(t.TempDir(), "args.txt")
			writeRecordingDocker(t, argsFile)

			dockerExec := &DockerExecutor{
				projectRoot:        t.TempDir(),
				composeProjectName: tc.projectName,
			}

			require.NoError(t, dockerExec.StopEnvironment(t.Context(), tc.opts))

			assert.Equal(t, tc.want, recordedArgs(t, argsFile))
		})
	}
}

func TestDockerExecutorStopEnvironmentRemovesInstallLockWithData(t *testing.T) {
	writeRecordingDocker(t, filepath.Join(t.TempDir(), "args"))

	t.Run("removes install.lock with the volumes", func(t *testing.T) {
		root := t.TempDir()
		lock := filepath.Join(root, "install.lock")
		require.NoError(t, os.WriteFile(lock, nil, 0o644))

		err := (&DockerExecutor{
			projectRoot: root,
		}).StopEnvironment(t.Context(), StopOptions{
			RemoveVolumes: true,
		})

		require.NoError(t, err)
		assert.NoFileExists(t, lock)
	})

	t.Run("keeps install.lock without removing data", func(t *testing.T) {
		root := t.TempDir()
		lock := filepath.Join(root, "install.lock")
		require.NoError(t, os.WriteFile(lock, nil, 0o644))

		err := (&DockerExecutor{
			projectRoot: root,
		}).StopEnvironment(t.Context(), StopOptions{})

		require.NoError(t, err)
		assert.FileExists(t, lock)
	})

	t.Run("succeeds without install.lock", func(t *testing.T) {
		err := (&DockerExecutor{
			projectRoot: t.TempDir(),
		}).StopEnvironment(t.Context(), StopOptions{
			RemoveVolumes: true,
		})

		assert.NoError(t, err)
	})
}
