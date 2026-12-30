package executor

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func testSSHExecutor() *SSHExecutor {
	return &SSHExecutor{
		host:        "shop.example.com",
		user:        "deploy",
		directory:   "/var/www/shop",
		projectRoot: "/project",
	}
}

func TestSSHRemotePHPCommand(t *testing.T) {
	e := testSSHExecutor()
	e.port = 2222
	e.identityFile = "/keys/deploy key"
	e.phpBinary = "/opt/php's bin/php"
	p := e.RemotePHPCommand(t.Context(), "-r", `echo "hello";`, "--", "secret's value")
	assert.Equal(t, []string{
		"ssh", "-o", "ControlMaster=auto", "-o", "ControlPath=" + e.controlPath(),
		"-o", "ControlPersist=10m", "-o", "LogLevel=ERROR", "-p", "2222", "-i", "/keys/deploy key",
		"-T", "--", "deploy@shop.example.com",
		`exec '/opt/php'\''s bin/php' -r 'echo "hello";' -- 'secret'\''s value'`,
	}, p.Cmd.Args)
	assert.Nil(t, p.Cmd.Stdin)
	assert.Nil(t, p.Cmd.Stdout)
	assert.Nil(t, p.Cmd.Stderr)
	assert.Empty(t, p.Cmd.Dir)
	e.phpBinary = ""
	assert.Equal(t, "exec php -v", lastSSHShell(t, e.RemotePHPCommand(t.Context(), "-v")))
}

func TestSSHRemotePHPCommandBecomesDeploymentUser(t *testing.T) {
	cfg := &shop.EnvironmentConfig{
		Type: TypeSSH,
		SSH: &shop.EnvironmentSSHConfig{
			Host:       "host",
			User:       "login",
			Directory:  "/srv/shop",
			BecomeUser: "shop",
			PHPBinary:  "/opt/php bin/php",
			PHPArgs:    []string{"-d", "memory_limit=512M"},
		},
	}
	e, err := New("/project", cfg, &shop.Config{})
	require.NoError(t, err)
	cmd := e.(*SSHExecutor).RemotePHPCommand(t.Context(), "-v")
	assert.Contains(t, cmd.Cmd.Args, "login@host")
	assert.Equal(t, "exec sudo -n -H -u shop -- '/opt/php bin/php' -d memory_limit=512M -v", lastSSHShell(t, cmd))
}

func TestSSHRemotePHPCommandStreams(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX shell")
	}
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(testhelper.ShellScript(t, "cat\nprintf diagnostic >&2\n")), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e := testSSHExecutor()
	e.directory = "/does/not/exist/current"
	p := e.RemotePHPCommand(t.Context(), "-r", "unused")
	p.Cmd.Stdin = strings.NewReader("private input")
	var stdout, stderr bytes.Buffer
	p.Cmd.Stdout = &stdout
	p.Cmd.Stderr = &stderr
	require.NoError(t, p.Run())
	assert.Equal(t, "private input", stdout.String())
	assert.Equal(t, "diagnostic", stderr.String())
}

func TestNewSSHExecutor(t *testing.T) {
	cfg := &shop.EnvironmentConfig{
		Type: "ssh",
		SSH: &shop.EnvironmentSSHConfig{
			Host:      "shop.example.com",
			User:      "deploy",
			Directory: "/var/www/shop",
		},
	}

	e, err := New("/project", cfg, &shop.Config{})
	assert.NoError(t, err)
	assert.Equal(t, "ssh", e.Type())
}

func TestNewSSHExecutorValidation(t *testing.T) {
	tests := []struct {
		name    string
		cfg     *shop.EnvironmentConfig
		wantErr string
	}{
		{
			name: "missing ssh section",
			cfg: &shop.EnvironmentConfig{
				Type: "ssh",
			},
			wantErr: "requires an ssh section",
		},
		{
			name: "missing host",
			cfg: &shop.EnvironmentConfig{
				Type: "ssh",
				SSH: &shop.EnvironmentSSHConfig{
					Directory: "/var/www/shop",
				},
			},
			wantErr: "requires ssh.host",
		},
		{
			name: "missing directory",
			cfg: &shop.EnvironmentConfig{
				Type: "ssh",
				SSH: &shop.EnvironmentSSHConfig{
					Host: "shop.example.com",
				},
			},
			wantErr: "requires ssh.directory",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New("/project", tc.cfg, &shop.Config{})
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// lastSSHShell returns the remote shell snippet (the final ssh argument) of a
// built process.
func lastSSHShell(t *testing.T, p *Process) string {
	t.Helper()

	require.Equal(t, "ssh", filepath.Base(p.Cmd.Path))
	require.NotEmpty(t, p.Cmd.Args)

	return p.Cmd.Args[len(p.Cmd.Args)-1]
}

func TestSSHExecutorConsoleCommand(t *testing.T) {
	e := testSSHExecutor()

	p := e.ConsoleCommand(t.Context(), "cache:clear")

	wantArgs := []string{
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=" + e.controlPath(),
		"-o", "ControlPersist=10m",
		"-o", "LogLevel=ERROR",
		"-T",
		"--",
		"deploy@shop.example.com",
		"cd /var/www/shop && php bin/console cache:clear",
	}
	assert.Equal(t, append([]string{"ssh"}, wantArgs...), p.Cmd.Args)
}

func TestSSHExecutorPipeliningArgs(t *testing.T) {
	e := testSSHExecutor()

	for _, p := range []*Process{
		e.ConsoleCommand(t.Context(), "cache:clear"),
		e.ComposerCommand(t.Context(), "install"),
		e.PHPCommand(t.Context(), "-v"),
		e.NPMCommand(t.Context(), "run", "dev"),
	} {
		args := strings.Join(p.Cmd.Args, " ")
		assert.Contains(t, args, "ControlMaster=auto")
		assert.Contains(t, args, "ControlPath=")
		assert.Contains(t, args, "ControlPersist=")
	}
}

func TestSSHExecutorControlPathStaysShort(t *testing.T) {
	e := testSSHExecutor()

	// ssh appends a random suffix (~17 chars) while binding the socket, and
	// sun_path is limited to 104 bytes on macOS.
	assert.LessOrEqual(t, len(e.controlPath())+17, 104, "control socket path plus ssh suffix must fit into sun_path")
}

func TestSSHExecutorTargetVariants(t *testing.T) {
	e := &SSHExecutor{
		host:      "shop.example.com",
		directory: "/var/www/shop",
	}

	p := e.PHPCommand(t.Context(), "-v")
	assert.Contains(t, p.Cmd.Args, "shop.example.com", "without user the bare host is the target")
	assert.NotContains(t, p.Cmd.Args, "-p", "default port 22 must not be passed")

	e = &SSHExecutor{
		host:         "shop.example.com",
		user:         "deploy",
		port:         2222,
		directory:    "/var/www/shop",
		identityFile: "/keys/id_ed25519",
	}

	p = e.PHPCommand(t.Context(), "-v")
	assert.Contains(t, p.Cmd.Args, "deploy@shop.example.com")
	assert.Contains(t, p.Cmd.Args, "-p")
	assert.Contains(t, p.Cmd.Args, "2222")
	assert.Contains(t, p.Cmd.Args, "-i")
	assert.Contains(t, p.Cmd.Args, "/keys/id_ed25519")
}

func TestSSHExecutorCommandVariants(t *testing.T) {
	e := testSSHExecutor()

	tests := []struct {
		name string
		p    *Process
		want string
	}{
		{"composer", e.ComposerCommand(t.Context(), "install", "--no-dev"), "cd /var/www/shop && composer install --no-dev"},
		{"php", e.PHPCommand(t.Context(), "-r", "echo 1;"), "cd /var/www/shop && php -r 'echo 1;'"},
		{"npm", e.NPMCommand(t.Context(), "run", "build"), "cd /var/www/shop && npm run build"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, lastSSHShell(t, tc.p))
		})
	}
}

func TestSSHExecutorQuotesArguments(t *testing.T) {
	e := testSSHExecutor()

	p := e.ConsoleCommand(t.Context(), "snippet:import", "--include-queries='ALTER TABLE'")

	assert.Equal(t, `cd /var/www/shop && php bin/console snippet:import '--include-queries='\''ALTER TABLE'\'''`, lastSSHShell(t, p))
}

func TestSSHExecutorEnvIsSortedAndQuoted(t *testing.T) {
	e := testSSHExecutor().WithEnv(map[string]string{
		"ZULU":  "last",
		"APP":   "with space",
		"FIRST": "1",
	})

	p := e.PHPCommand(t.Context(), "-v")

	shell := lastSSHShell(t, p)
	assert.Contains(t, shell, "APP='with space' FIRST=1 ZULU=last php -v")
	assert.Less(t, strings.Index(shell, "APP="), strings.Index(shell, "FIRST="))
	assert.Less(t, strings.Index(shell, "FIRST="), strings.Index(shell, "ZULU="))
}

func TestSSHExecutorWithEnvNormalizesProjectRoots(t *testing.T) {
	e := testSSHExecutor().WithEnv(map[string]string{
		"PROJECT_ROOT": "/project",
		"ADMIN_ROOT":   "/project/vendor/shopware/administration/Resources/app/administration",
		"UNRELATED":    "/elsewhere",
	})

	p := e.PHPCommand(t.Context(), "-v")
	shell := lastSSHShell(t, p)

	assert.Contains(t, shell, "PROJECT_ROOT=/var/www/shop")
	assert.Contains(t, shell, "ADMIN_ROOT=/var/www/shop/vendor/shopware/administration/Resources/app/administration")
	assert.Contains(t, shell, "UNRELATED=/elsewhere")
}

func TestSSHExecutorWithRelDir(t *testing.T) {
	e := testSSHExecutor().WithRelDir("custom/plugins/SwagTest")

	p := e.ComposerCommand(t.Context(), "dump-autoload")

	assert.Equal(t, "cd /var/www/shop/custom/plugins/SwagTest && composer dump-autoload", lastSSHShell(t, p))
}

func TestSSHExecutorPHPBinary(t *testing.T) {
	cfg := &shop.EnvironmentConfig{
		Type: "ssh",
		SSH: &shop.EnvironmentSSHConfig{
			Host:      "shop.example.com",
			User:      "deploy",
			Directory: "/var/www/shop",
			PHPBinary: "/usr/bin/php8.3",
		},
	}

	e, err := New("/project", cfg, &shop.Config{})
	require.NoError(t, err)

	p := e.ConsoleCommand(t.Context(), "cache:clear")
	assert.Equal(t, "cd /var/www/shop && /usr/bin/php8.3 bin/console cache:clear", lastSSHShell(t, p))

	p = e.PHPCommand(t.Context(), "-v")
	assert.Equal(t, "cd /var/www/shop && /usr/bin/php8.3 -v", lastSSHShell(t, p))

	// WithEnv and WithRelDir keep the configured binary.
	p = e.WithEnv(map[string]string{"FOO": "bar"}).PHPCommand(t.Context(), "-v")
	assert.Contains(t, lastSSHShell(t, p), "/usr/bin/php8.3 -v")

	p = e.WithRelDir("custom/plugins/Foo").PHPCommand(t.Context(), "-v")
	assert.Equal(t, "cd /var/www/shop/custom/plugins/Foo && /usr/bin/php8.3 -v", lastSSHShell(t, p))
}

func TestSSHExecutorPHPArgs(t *testing.T) {
	cfg := &shop.EnvironmentConfig{
		Type: "ssh",
		SSH: &shop.EnvironmentSSHConfig{
			Host:      "shop.example.com",
			User:      "deploy",
			Directory: "/var/www/shop",
			PHPBinary: "/usr/bin/php8.3",
			PHPArgs:   []string{"-d", "memory_limit=512M", "-c", "/etc/php/custom.ini"},
		},
	}

	e, err := New("/project", cfg, &shop.Config{})
	require.NoError(t, err)
	sshExec, ok := e.(*SSHExecutor)
	require.True(t, ok, "expected *SSHExecutor")

	p := e.PHPCommand(t.Context(), "-v")
	assert.Equal(t, "cd /var/www/shop && /usr/bin/php8.3 -d memory_limit=512M -c /etc/php/custom.ini -v", lastSSHShell(t, p))

	p = e.ConsoleCommand(t.Context(), "cache:clear")
	assert.Equal(t, "cd /var/www/shop && /usr/bin/php8.3 -d memory_limit=512M -c /etc/php/custom.ini bin/console cache:clear", lastSSHShell(t, p))

	p = sshExec.RemotePHPCommand(t.Context(), "-v")
	assert.Equal(t, "exec /usr/bin/php8.3 -d memory_limit=512M -c /etc/php/custom.ini -v", lastSSHShell(t, p))

	// WithEnv and WithRelDir keep the configured args.
	p = e.WithEnv(map[string]string{"FOO": "bar"}).PHPCommand(t.Context(), "-v")
	assert.Contains(t, lastSSHShell(t, p), "/usr/bin/php8.3 -d memory_limit=512M -c /etc/php/custom.ini -v")

	p = e.WithRelDir("custom/plugins/Foo").PHPCommand(t.Context(), "-v")
	assert.Equal(t, "cd /var/www/shop/custom/plugins/Foo && /usr/bin/php8.3 -d memory_limit=512M -c /etc/php/custom.ini -v", lastSSHShell(t, p))
}

func TestSSHExecutorPHPArgsQuoting(t *testing.T) {
	e := &SSHExecutor{
		host:      "shop.example.com",
		directory: "/var/www/shop",
		phpArgs:   []string{"-d", "memory_limit=512 M"},
	}

	p := e.PHPCommand(t.Context(), "-v")
	assert.Equal(t, "cd /var/www/shop && php -d 'memory_limit=512 M' -v", lastSSHShell(t, p))
}

func TestSSHExecutorTTY(t *testing.T) {
	e := testSSHExecutor()

	p := e.ConsoleCommand(WithTTY(t.Context()), "cache:clear")
	assert.Contains(t, p.Cmd.Args, "-t", "WithTTY must request a TTY")
	assert.NotContains(t, p.Cmd.Args, "-T")

	p = e.ConsoleCommand(t.Context(), "cache:clear")
	assert.Contains(t, p.Cmd.Args, "-T", "TTY must be disabled by default")
	assert.NotContains(t, p.Cmd.Args, "-t")
}

func TestSSHExecutorNormalizePath(t *testing.T) {
	e := testSSHExecutor()

	assert.Equal(t, "/var/www/shop/custom/plugins/Foo", e.NormalizePath("/project/custom/plugins/Foo"))
	assert.Equal(t, "/outside/project", e.NormalizePath("/outside/project"))

	noRoot := &SSHExecutor{
		host:      "shop.example.com",
		directory: "/var/www/shop",
	}
	assert.Equal(t, "/project/custom/plugins/Foo", noRoot.NormalizePath("/project/custom/plugins/Foo"))
}

func TestSSHExecutorEnvironmentLifecycleUnsupported(t *testing.T) {
	e := testSSHExecutor()

	assert.ErrorIs(t, e.StartEnvironment(t.Context()), ErrNotSupported)
	assert.ErrorIs(t, e.StopEnvironment(t.Context(), StopOptions{}), ErrNotSupported)

	running, err := e.EnvironmentStatus(t.Context())
	assert.ErrorIs(t, err, ErrNotSupported)
	assert.False(t, running)
}

// writeRecordingSSH installs an ssh stub on PATH that records its arguments
// into argsFile and prints the content of outputFile, simulating a remote
// command result. When failPattern is non-empty, invocations containing it
// exit non-zero, simulating a failing remote command. When socketFile is
// non-empty, invocations querying the MySQL socket print its content
// instead.
func writeRecordingSSH(t *testing.T, argsFile, outputFile, failPattern, socketFile string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("fake ssh binary requires a POSIX shell")
	}

	shPath, err := exec.LookPath("sh")
	require.NoError(t, err)
	// Absolute path: the stub replaces PATH, so a bare cat would not resolve.
	// Look it up from the test environment instead of assuming /bin/cat, which
	// is absent in sandboxes that only provide /bin/sh (Nix).
	catPath, err := exec.LookPath("cat")
	require.NoError(t, err)

	failSnippet := ""
	if failPattern != "" {
		failSnippet = fmt.Sprintf("case \"$*\" in *%s*) exit 1 ;; esac\n", failPattern)
	}

	socketSnippet := ""
	if socketFile != "" {
		socketSnippet = fmt.Sprintf("case \"$*\" in *default_socket*) %q %q; exit 0 ;; esac\n", catPath, socketFile)
	}

	script := fmt.Sprintf("#!%s\nprintf '%%s\\n' \"$@\" > %q\n%s%s%q %q\n", shPath, argsFile, failSnippet, socketSnippet, catPath, outputFile)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", dir)
}

func TestSSHExecutorDatabaseConnection(t *testing.T) {
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args.txt")
	envFile := filepath.Join(tmp, "env.txt")

	require.NoError(t, os.WriteFile(envFile, []byte(`{"APP_ENV":"prod","DATABASE_URL":"mysql://app:secret@db.internal:3307/shopware_prod"}`), 0o644))
	writeRecordingSSH(t, argsFile, envFile, "", "")

	e := testSSHExecutor()

	conn, err := e.DatabaseConnection(t.Context())
	require.NoError(t, err)

	assert.Equal(t, "db.internal", conn.Host)
	assert.Equal(t, "3307", conn.Port)
	assert.Equal(t, "app", conn.Username)
	assert.Equal(t, "secret", conn.Password)
	assert.Equal(t, "shopware_prod", conn.Database)

	cfg, err := conn.MySQLConfig()
	require.NoError(t, err)
	assert.NotEqual(t, "tcp", cfg.Net, "SSH connections must be tunneled through a registered dialer network")
	assert.True(t, strings.HasPrefix(cfg.Net, "shopware-cli-ssh-"))
	assert.Equal(t, "db.internal:3307", cfg.Addr, "the dialer receives the remote address")

	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "deploy@shop.example.com")
	assert.Contains(t, string(recorded), "dump-env", "DATABASE_URL is resolved via deployment-helper dump-env")
}

func TestSSHExecutorDatabaseConnectionMissingDeploymentHelper(t *testing.T) {
	tmp := t.TempDir()
	envFile := filepath.Join(tmp, "env.txt")

	require.NoError(t, os.WriteFile(envFile, nil, 0o644))
	writeRecordingSSH(t, filepath.Join(tmp, "args.txt"), envFile, "test -x", "")

	e := testSSHExecutor()

	_, err := e.DatabaseConnection(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shopware-deployment-helper not found")
	assert.Contains(t, err.Error(), "composer require shopware/deployment-helper")
}

func TestSSHExecutorDatabaseConnectionOutdatedDeploymentHelper(t *testing.T) {
	tmp := t.TempDir()
	envFile := filepath.Join(tmp, "env.txt")

	require.NoError(t, os.WriteFile(envFile, nil, 0o644))
	writeRecordingSSH(t, filepath.Join(tmp, "args.txt"), envFile, "dump-env", "")

	e := testSSHExecutor()

	_, err := e.DatabaseConnection(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "composer update shopware/deployment-helper")
}

func TestSSHExecutorDatabaseConnectionDefaults(t *testing.T) {
	tmp := t.TempDir()
	envFile := filepath.Join(tmp, "env.txt")

	require.NoError(t, os.WriteFile(envFile, []byte(`{"APP_ENV":"prod"}`), 0o644))
	writeRecordingSSH(t, filepath.Join(tmp, "args.txt"), envFile, "", "")

	e := testSSHExecutor()

	conn, err := e.DatabaseConnection(t.Context())
	require.NoError(t, err)

	assert.Equal(t, "127.0.0.1", conn.Host)
	assert.Equal(t, "3306", conn.Port)
	assert.Equal(t, "shopware", conn.Database)
	cfg, err := conn.MySQLConfig()
	require.NoError(t, err)
	assert.NotEqual(t, "tcp", cfg.Net)
}

func TestSSHExecutorDatabaseConnectionLocalhostSocket(t *testing.T) {
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args.txt")
	envFile := filepath.Join(tmp, "env.txt")
	socketFile := filepath.Join(tmp, "socket.txt")

	require.NoError(t, os.WriteFile(envFile, []byte(`{"DATABASE_URL":"mysql://app:secret@localhost/shopware_prod"}`), 0o644))
	require.NoError(t, os.WriteFile(socketFile, []byte("/run/mysqld/mysqld.sock\n"), 0o644))
	writeRecordingSSH(t, argsFile, envFile, "", socketFile)

	e := testSSHExecutor()

	conn, err := e.DatabaseConnection(t.Context())
	require.NoError(t, err)

	assert.Equal(t, "localhost", conn.Host)
	assert.Equal(t, "shopware_prod", conn.Database)

	socket, err := e.remoteMySQLSocket(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "/run/mysqld/mysqld.sock", socket)

	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "default_socket", "the remote PHP socket configuration is queried")
}

func TestSSHExecutorDatabaseConnectionExplicitSocket(t *testing.T) {
	e := testSSHExecutor()
	e.env = map[string]string{"DATABASE_URL": "mysql://app:secret@localhost/shop?unix_socket=/run/custom.sock"}
	// No remote PHP or SSH command is needed until the connection is opened.
	conn, err := e.DatabaseConnection(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "/run/custom.sock", conn.Addr())
	cfg, err := conn.MySQLConfig()
	require.NoError(t, err)
	assert.NotEqual(t, "unix", cfg.Net)
	assert.NotEqual(t, "tcp", cfg.Net)
}

func TestDialViaSSHUnixSocket(t *testing.T) {
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args.txt")
	outFile := filepath.Join(tmp, "out.txt")

	require.NoError(t, os.WriteFile(outFile, nil, 0o644))
	writeRecordingSSH(t, argsFile, outFile, "", "")

	c, err := dialViaSSH(t.Context(), []string{"-T"}, "deploy@shop.example.com", "/run/mysqld/mysqld.sock")
	require.NoError(t, err)
	defer func() { require.NoError(t, c.Close()) }()

	// Drain the connection: the stub exits after printing, which guarantees
	// it recorded its arguments before we read them.
	_, err = io.ReadAll(c)
	require.NoError(t, err)

	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "-W")
	assert.Contains(t, string(recorded), "/run/mysqld/mysqld.sock")
	assert.Contains(t, string(recorded), "--\ndeploy@shop.example.com")
}

func TestSSHExecutorDatabaseConnectionEnvOverride(t *testing.T) {
	e := testSSHExecutor().WithEnv(map[string]string{
		"DATABASE_URL": "mysql://root:root@127.0.0.1:3306/override",
	})

	conn, err := e.DatabaseConnection(t.Context())
	require.NoError(t, err)

	assert.Equal(t, "override", conn.Database, "executor env wins without any ssh call")
}

func TestSSHExecutorAvailableLogFiles(t *testing.T) {
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args.txt")
	outFile := filepath.Join(tmp, "out.txt")

	require.NoError(t, os.WriteFile(outFile, []byte(`[{"name":"prod.log","size":10,"mtime":2000}]`), 0o644))
	writeRecordingSSH(t, argsFile, outFile, "", "")

	e := testSSHExecutor()

	files, err := e.AvailableLogFiles(t.Context())
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "prod.log", files[0].Name)

	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "/var/www/shop/var/log/*.log")
}

func TestSSHExecutorAvailableLogFilesWithRelDir(t *testing.T) {
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args.txt")
	outFile := filepath.Join(tmp, "out.txt")

	require.NoError(t, os.WriteFile(outFile, []byte(`[{"name":"prod.log","size":10,"mtime":2000}]`), 0o644))
	writeRecordingSSH(t, argsFile, outFile, "", "")

	e := testSSHExecutor().WithRelDir("custom/plugins/Foo")

	_, err := e.AvailableLogFiles(t.Context())
	require.NoError(t, err)

	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "/var/www/shop/custom/plugins/Foo/var/log/*.log")
}

func TestSSHExecutorGetLog(t *testing.T) {
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args.txt")
	outFile := filepath.Join(tmp, "out.txt")

	require.NoError(t, os.WriteFile(outFile, []byte("line1\nline2\n"), 0o644))
	writeRecordingSSH(t, argsFile, outFile, "", "")

	e := testSSHExecutor()

	var buf bytes.Buffer
	require.NoError(t, e.GetLog(t.Context(), "prod.log", 100, false, &buf))
	assert.Equal(t, "line1\nline2\n", buf.String())

	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "tail -n 100 /var/www/shop/var/log/prod.log")
}

func TestSSHExecutorGetLogWithRelDir(t *testing.T) {
	tmp := t.TempDir()
	argsFile := filepath.Join(tmp, "args.txt")
	outFile := filepath.Join(tmp, "out.txt")

	require.NoError(t, os.WriteFile(outFile, []byte("line1\n"), 0o644))
	writeRecordingSSH(t, argsFile, outFile, "", "")

	e := testSSHExecutor().WithRelDir("custom/plugins/Foo")

	var buf bytes.Buffer
	require.NoError(t, e.GetLog(t.Context(), "prod.log", 100, false, &buf))

	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "tail -n 100 /var/www/shop/custom/plugins/Foo/var/log/prod.log")
}

func TestShellQuoteArg(t *testing.T) {
	assert.Equal(t, "cache:clear", shellQuoteArg("cache:clear"))
	assert.Equal(t, "''", shellQuoteArg(""))
	assert.Equal(t, "'with space'", shellQuoteArg("with space"))
	assert.Equal(t, `'it'\''s'`, shellQuoteArg("it's"))
	assert.Equal(t, "'semi;colon'", shellQuoteArg("semi;colon"))
	assert.Equal(t, "'dollar$var'", shellQuoteArg("dollar$var"))
}

func TestSSHSocketDelimiterEscaping(t *testing.T) {
	for _, tc := range []struct{ addr, want string }{
		{"/run/mysql:blue.sock", `/run/mysql\:blue.sock`},
		{`/run/mysql\blue:one.sock`, `/run/mysql\\blue\:one.sock`},
		{"db.example.com:3306", "db.example.com:3306"},
		{"[::1]:3306", "[::1]:3306"},
	} {
		t.Run(tc.addr, func(t *testing.T) {
			tmp := t.TempDir()
			args := filepath.Join(tmp, "args")
			out := filepath.Join(tmp, "out")
			require.NoError(t, os.WriteFile(out, nil, 0644))
			writeRecordingSSH(t, args, out, "", "")
			c, err := dialViaSSH(t.Context(), nil, "example.invalid", tc.addr)
			require.NoError(t, err)
			_, err = io.ReadAll(c)
			require.NoError(t, err)
			require.NoError(t, c.Close())
			recorded, err := os.ReadFile(args)
			require.NoError(t, err)
			assert.Contains(t, string(recorded), "-W\n"+tc.want+"\n")
		})
	}
}
