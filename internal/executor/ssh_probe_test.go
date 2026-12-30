package executor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func TestParseSSHProbe(t *testing.T) {
	assert.Equal(t, SSHProbe{}, parseSSHProbe("Welcome to the server\n"))
	assert.Equal(t,
		SSHProbe{
			Connected:       true,
			ParentDirectory: true,
		},
		parseSSHProbe("motd banner\nconnected\nparent-directory\n"))
	assert.Equal(t,
		SSHProbe{
			Connected:        true,
			ParentDirectory:  true,
			Directory:        true,
			PHP:              true,
			Console:          true,
			Logs:             true,
			DeploymentHelper: true,
		},
		parseSSHProbe("connected\r\nparent-directory\ndirectory\nphp\nconsole\nlogs\ndeployment-helper\n"))
}

func TestSSHProbeScriptQuotesConfiguredValues(t *testing.T) {
	e := &SSHExecutor{
		host:      "shop.example.com",
		directory: "/srv/my shop/current",
		phpBinary: "/opt/php 8.3/bin/php",
		phpArgs:   []string{"-d", "memory_limit=512M"},
	}

	script := e.probeScript("deploy")

	assert.Contains(t, script, "test -d '/srv/my shop' && echo parent-directory")
	assert.Contains(t, script, "cd '/srv/my shop/current' 2>/dev/null || exit 0")
	assert.Contains(t, script, "'/opt/php 8.3/bin/php' -d memory_limit=512M -r 'exit(0);'")
	assert.Contains(t, script, "sudo -n -H -u deploy -- '/opt/php 8.3/bin/php' -d memory_limit=512M -r 'exit(0);'")
	// Login PHP must run before the directory check so undeployed hosts without become_user still check PHP.
	assert.Less(t,
		strings.Index(script, "'/opt/php 8.3/bin/php' -d memory_limit=512M -r 'exit(0);' >/dev/null 2>&1 && echo php"),
		strings.Index(script, "cd '/srv/my shop/current'"),
	)
}

func fakeSSH(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX shell")
	}
	bin := t.TempDir()
	args := filepath.Join(bin, "args")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+shellQuoteArg(args)+"\n"+script+"\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return args
}

func TestProbeSSHReportsWhatTheRemoteHostHas(t *testing.T) {
	args := fakeSSH(t, "printf 'connected\\nparent-directory\\ndirectory\\nphp\\nconsole\\n'")

	probe := ProbeSSH(t.Context(), &shop.EnvironmentSSHConfig{
		Host:      "shop.example.com",
		User:      "deploy",
		Port:      2222,
		Directory: "/srv/shop/current",
	})

	assert.True(t, probe.Connected)
	assert.True(t, probe.Console)
	assert.False(t, probe.DeploymentPHP)
	assert.False(t, probe.DeploymentHelper)
	assert.Empty(t, probe.Error)

	sent, err := os.ReadFile(args)
	require.NoError(t, err)
	// The probe must never wait for a password or passphrase.
	assert.Contains(t, string(sent), "BatchMode=yes\n")
	assert.Contains(t, string(sent), "-p\n2222\n")
	assert.Contains(t, string(sent), "deploy@shop.example.com\n")
}

func TestProbeSSHChecksDeploymentPHPBeforeTheFirstRollout(t *testing.T) {
	fakeSSH(t, "printf 'connected\\ndeployment-php\\nparent-directory\\n'")

	probe := ProbeSSH(t.Context(), &shop.EnvironmentSSHConfig{
		Host:       "shop.example.com",
		Directory:  "/srv/shop/current",
		BecomeUser: "deploy",
	})
	assert.True(t, probe.Connected)
	assert.True(t, probe.DeploymentPHP)
	assert.False(t, probe.Directory)
}

func TestProbeSSHKeepsTheClientErrorWhenUnreachable(t *testing.T) {
	fakeSSH(t, "echo 'ssh: connect to host shop.example.com port 22: Connection refused' >&2\nexit 255")

	probe := ProbeSSH(t.Context(), &shop.EnvironmentSSHConfig{
		Host:      "shop.example.com",
		Directory: "/srv/shop/current",
	})

	assert.False(t, probe.Connected)
	assert.Equal(t, "ssh: connect to host shop.example.com port 22: Connection refused", probe.Error)
}

func TestProbeSSHRejectsFailedCommandAfterPartialOutput(t *testing.T) {
	fakeSSH(t, "printf 'connected\\nparent-directory\\n'\necho 'Connection to shop.example.com closed by remote host.' >&2\nexit 255")

	probe := ProbeSSH(t.Context(), &shop.EnvironmentSSHConfig{
		Host:      "shop.example.com",
		Directory: "/srv/shop/current",
	})

	assert.False(t, probe.Connected)
	assert.False(t, probe.ParentDirectory)
	assert.Equal(t, "Connection to shop.example.com closed by remote host.", probe.Error)
}

func TestProbeSSHTimesOutAfterConnectedOutput(t *testing.T) {
	prev := sshProbeTimeout
	sshProbeTimeout = 100 * time.Millisecond
	t.Cleanup(func() { sshProbeTimeout = prev })

	fakeSSH(t, "printf 'connected\\n'\nexec sleep 5")

	probe := ProbeSSH(t.Context(), &shop.EnvironmentSSHConfig{
		Host:      "shop.example.com",
		Directory: "/srv/shop/current",
	})

	assert.False(t, probe.Connected)
	assert.Contains(t, probe.Error, "timed out")
}

func TestProbeSSHRespectsCallerCancellation(t *testing.T) {
	fakeSSH(t, "printf 'connected\\n'\nexec sleep 5")

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	probe := ProbeSSH(ctx, &shop.EnvironmentSSHConfig{
		Host:      "shop.example.com",
		Directory: "/srv/shop/current",
	})

	assert.False(t, probe.Connected)
	assert.NotEmpty(t, probe.Error)
}

func TestProbeSSHStopsChildOnTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix process groups")
	}
	prev := sshProbeTimeout
	sshProbeTimeout = 300 * time.Millisecond
	t.Cleanup(func() { sshProbeTimeout = prev })
	// A child keeping the output pipe open would otherwise stall until WaitDelay.
	fakeSSH(t, "echo connected\nsleep 3 &\nwait")
	probe := ProbeSSH(t.Context(), &shop.EnvironmentSSHConfig{
		Host:      "shop.example.com",
		Directory: "/srv/shop",
	})
	assert.Contains(t, probe.Error, "timed out")
	assert.Less(t, probe.Duration, time.Second)
}

func TestProbeChecksRelativePHPInProjectDirectory(t *testing.T) {
	// Run the actual probe script (the last SSH argument) from the login directory.
	fakeSSH(t, `while [ "$#" -gt 1 ]; do shift; done
exec sh -c "$1"`)

	for name, tc := range map[string]struct {
		directory, loginPHP, projectPHP, wantPHP bool
	}{
		"project only": {
			directory:  true,
			projectPHP: true,
			wantPHP:    true,
		},
		"login only": {
			directory: true,
			loginPHP:  true,
		},
		"both": {
			directory:  true,
			loginPHP:   true,
			projectPHP: true,
			wantPHP:    true,
		},
		"neither": {
			directory: true,
		},
		"before first rollout": {
			loginPHP: true,
			wantPHP:  true,
		},
		"before first rollout without PHP": {},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Chdir(home)
			project := filepath.Join(home, "shop")
			if tc.directory {
				require.NoError(t, os.Mkdir(project, 0o755))
			}
			installPHP := func(dir string) {
				t.Helper()
				require.NoError(t, os.Mkdir(filepath.Join(dir, "bin"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "bin/php"), []byte(testhelper.ShellScript(t, "exit 0\n")), 0o755))
			}
			if tc.loginPHP {
				installPHP(home)
			}
			if tc.projectPHP {
				installPHP(project)
			}

			probe := ProbeSSH(t.Context(), &shop.EnvironmentSSHConfig{
				Host:      "shop.example.com",
				Directory: project,
				PHPBinary: "bin/php",
			})
			require.True(t, probe.Connected, probe.Error)
			assert.Equal(t, tc.directory, probe.Directory)
			assert.Equal(t, tc.wantPHP, probe.PHP)
		})
	}
}
