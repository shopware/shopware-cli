package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	adminSdk "github.com/shopware/shopware-cli/internal/admin-api"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
)

type DockerExecutor struct {
	env         map[string]string
	projectRoot string
	relDir      string
	shopCfg     *shop.Config
	envCfg      *shop.EnvironmentConfig
	// composeProjectName pins the Compose project (-p) for every invocation.
	// It is resolved from the project .env once at construction: Compose
	// re-reads .env per command, so a mid-run rewrite of that file (e.g.
	// `composer recipes:install --force --reset` during an upgrade) would
	// otherwise silently disconnect running containers.
	composeProjectName string
}

// composeArgs starts a docker argument list for a compose subcommand, pinning
// the project name when one is known.
func (d *DockerExecutor) composeArgs(sub ...string) []string {
	args := []string{"compose"}
	if d.composeProjectName != "" {
		args = append(args, "-p", d.composeProjectName)
	}
	return append(args, sub...)
}

func (d *DockerExecutor) ConsoleCommand(ctx context.Context, args ...string) *Process {
	dockerArgs := d.baseArgs(ctx)
	dockerArgs = append(dockerArgs, "env-bridge", "php", consoleCommandName(ctx))
	dockerArgs = append(dockerArgs, args...)

	cmd := exec.CommandContext(ctx, "docker", dockerArgs...)
	applyDir(d.projectRoot, cmd)
	logCmd(ctx, cmd)
	return d.newProcess(cmd, append([]string{"php", consoleCommandName(ctx)}, args...))
}

func (d *DockerExecutor) ComposerCommand(ctx context.Context, args ...string) *Process {
	return d.Command(ctx, "composer", args...)
}

func (d *DockerExecutor) PHPCommand(ctx context.Context, args ...string) *Process {
	dockerArgs := d.baseArgs(ctx)
	dockerArgs = append(dockerArgs, "env-bridge", "php")
	dockerArgs = append(dockerArgs, args...)

	cmd := exec.CommandContext(ctx, "docker", dockerArgs...)
	applyDir(d.projectRoot, cmd)
	logCmd(ctx, cmd)
	return d.newProcess(cmd, append([]string{"php"}, args...))
}

func (d *DockerExecutor) NPMCommand(ctx context.Context, args ...string) *Process {
	dockerArgs := d.baseArgs(ctx)
	dockerArgs = append(dockerArgs, "env-bridge", "npm")
	dockerArgs = append(dockerArgs, args...)

	cmd := exec.CommandContext(ctx, "docker", dockerArgs...)
	applyDir(d.projectRoot, cmd)
	logCmd(ctx, cmd)
	return d.newProcess(cmd, append([]string{"npm"}, args...))
}

func (d *DockerExecutor) Command(ctx context.Context, name string, args ...string) *Process {
	dockerArgs := d.baseArgs(ctx)
	dockerArgs = append(dockerArgs, name)
	dockerArgs = append(dockerArgs, args...)

	cmd := exec.CommandContext(ctx, "docker", dockerArgs...)
	applyDir(d.projectRoot, cmd)
	logCmd(ctx, cmd)
	return d.newProcess(cmd, append([]string{name}, args...))
}

func (d *DockerExecutor) AvailableLogFiles(ctx context.Context) ([]LogFile, error) {
	logDir := d.NormalizePath(filepath.Join(d.projectRoot, "var", "log"))

	out, err := d.PHPCommand(ctx, "-r", listLogFilesPHP(logDir)).Output()
	if err != nil {
		return nil, fmt.Errorf("could not list log files: %w", err)
	}

	return parseLogFiles(out)
}

func (d *DockerExecutor) GetLog(ctx context.Context, file string, lines int, follow bool, w io.Writer) error {
	tail := tailArgs(d.NormalizePath(logFilePath(d.projectRoot, file)), lines, follow)

	dockerArgs := d.baseArgs(ctx)
	dockerArgs = append(dockerArgs, "tail")
	dockerArgs = append(dockerArgs, tail...)

	cmd := exec.CommandContext(ctx, "docker", dockerArgs...)
	applyDir(d.projectRoot, cmd)
	logCmd(ctx, cmd)

	return runStreaming(ctx, cmd, w)
}

func (d *DockerExecutor) NormalizePath(hostPath string) string {
	if d.projectRoot == "" {
		return hostPath
	}

	rel, err := filepath.Rel(d.projectRoot, hostPath)
	if err != nil {
		return hostPath
	}

	return filepath.Join("/var/www/html", rel)
}

func (d *DockerExecutor) Type() string {
	return TypeDocker
}

func (d *DockerExecutor) WithEnv(env map[string]string) Executor {
	projectRootEnv := []string{"PROJECT_ROOT", "ADMIN_ROOT", "STOREFRONT_ROOT"}

	for _, k := range projectRootEnv {
		if _, ok := env[k]; ok {
			if strings.HasPrefix(env[k], d.projectRoot) {
				env[k] = d.NormalizePath(env[k])
			}
		}
	}

	return &DockerExecutor{
		env:                mergeEnv(d.env, env),
		projectRoot:        d.projectRoot,
		relDir:             d.relDir,
		shopCfg:            d.shopCfg,
		envCfg:             d.envCfg,
		composeProjectName: d.composeProjectName,
	}
}

func (d *DockerExecutor) WithRelDir(relDir string) Executor {
	return &DockerExecutor{
		env:                d.env,
		projectRoot:        d.projectRoot,
		relDir:             relDir,
		shopCfg:            d.shopCfg,
		envCfg:             d.envCfg,
		composeProjectName: d.composeProjectName,
	}
}

func (d *DockerExecutor) AdminAPIClient(ctx context.Context) (*adminSdk.Client, error) {
	return adminAPIClient(ctx, d.shopCfg, d.envCfg)
}

func (d *DockerExecutor) ShopConfig() *shop.Config {
	return d.shopCfg
}

// DatabaseConnection resolves the database credentials as seen inside the
// compose network and translates the service host to the port published on
// the host machine.
func (d *DockerExecutor) DatabaseConnection(ctx context.Context, endpoints ...DatabaseEndpoint) (*DatabaseConnection, error) {
	conn := defaultDatabaseConnection()
	conn.Host = "database"

	// An explicit DATABASE_URL override skips the container lookup entirely,
	// the TLS variables then come from the executor env as well.
	values := d.env
	if d.env["DATABASE_URL"] == "" {
		containerEnv, err := d.containerEnv(ctx)
		if err != nil {
			return nil, err
		}

		values = containerEnv
		for k, v := range d.env {
			if v != "" {
				values[k] = v
			}
		}
	}

	if databaseURL := values["DATABASE_URL"]; databaseURL != "" {
		if err := applyDatabaseURL(conn, databaseURL); err != nil {
			return nil, err
		}
	}

	applyDatabaseEndpoints(conn, endpoints)

	// A path inside the container must never be dialed as a host socket.
	if conn.UnixSocket != "" {
		return nil, errors.New("cannot connect to a container MySQL unix socket from the host; use a TCP database URL")
	}

	// Certificate paths refer to the web container, so read them there.
	readFile := func(path string) ([]byte, error) {
		return d.containerOutput(ctx, "cat", path)
	}

	applyDatabaseTLSEnv(conn, func(key string) string { return values[key] }, readFile)

	// The host part of DATABASE_URL is only resolvable inside the compose
	// network when it names a compose service. Swap it for the address the
	// port is published on.
	if err := d.resolvePublishedPort(ctx, conn); err != nil {
		return nil, err
	}

	return conn, nil
}

// containerEnv returns the environment of the web container.
func (d *DockerExecutor) containerEnv(ctx context.Context) (map[string]string, error) {
	out, err := d.containerOutput(ctx, "env")
	if err != nil {
		return nil, fmt.Errorf("could not read DATABASE_URL from the web container, is the environment running?: %w", err)
	}

	values := make(map[string]string)
	for _, line := range strings.Split(string(out), "\n") {
		key, value, found := strings.Cut(strings.TrimRight(line, "\r"), "=")
		if found && key != "" {
			values[key] = value
		}
	}

	return values, nil
}

// containerOutput runs a command in the web container and returns its stdout.
func (d *DockerExecutor) containerOutput(ctx context.Context, args ...string) ([]byte, error) {
	// Always disable TTY: this captures stdout and is never interactive.
	cmd := exec.CommandContext(ctx, "docker", append([]string{"compose", "exec", "-T", "web"}, args...)...)
	cmd.Dir = d.projectRoot
	logCmd(ctx, cmd)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w\n%s", err, stderr.String())
	}

	return stdout.Bytes(), nil
}

// resolvePublishedPort rewrites conn's address to the host-published mapping
// of the compose service it points at. When the host is not a compose service
// (external database), the address is kept untouched.
func (d *DockerExecutor) resolvePublishedPort(ctx context.Context, conn *DatabaseConnection) error {
	cmd := exec.CommandContext(ctx, "docker", "compose", "port", conn.Host, conn.Port)
	cmd.Dir = d.projectRoot
	logCmd(ctx, cmd)

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		message := stderr.String()
		if strings.Contains(message, "no such service") {
			return nil
		}

		// Compose can report the same error for an unknown or stopped service.
		if strings.Contains(message, fmt.Sprintf("service %q is not running", conn.Host)) && d.composeServiceAbsent(ctx, conn.Host) {
			return nil
		}

		return fmt.Errorf("could not resolve published port of service %q: %w\n%s", conn.Host, err, message)
	}

	published := strings.TrimSpace(stdout.String())
	if line, _, found := strings.Cut(published, "\n"); found {
		published = strings.TrimSpace(line)
	}

	host, port, err := net.SplitHostPort(published)
	if err != nil || port == "0" {
		return fmt.Errorf("service %q does not publish port %s to the host, regenerate the compose file by restarting the environment (shopware-cli project dev)", conn.Host, conn.Port)
	}

	if host == "0.0.0.0" || host == "::" || host == "" {
		host = "127.0.0.1"
	}

	// The certificate is issued for the service, not the published address.
	if conn.TLS.ServerName == "" {
		conn.TLS.ServerName = conn.Host
	}

	conn.Host = host
	conn.Port = port

	return nil
}

// composeServiceAbsent reports whether Compose confirms that service is undefined.
func (d *DockerExecutor) composeServiceAbsent(ctx context.Context, service string) bool {
	// Include services from inactive profiles when checking whether one is defined.
	cmd := exec.CommandContext(ctx, "docker", "compose", "--profile", "*", "config", "--services")
	cmd.Dir = d.projectRoot
	logCmd(ctx, cmd)

	output, err := cmd.Output()
	if err != nil {
		return false
	}
	for name := range strings.Lines(string(output)) {
		if strings.TrimSpace(name) == service {
			return false
		}
	}
	return true
}

func (d *DockerExecutor) containerWorkdir() string {
	if d.relDir == "" {
		return "/var/www/html"
	}

	return filepath.Join("/var/www/html", d.relDir)
}

func (d *DockerExecutor) newProcess(cmd *exec.Cmd, innerArgs []string) *Process {
	projectRoot := d.projectRoot
	pattern := strings.Join(innerArgs, " ")

	return &Process{
		Cmd: cmd,
		stop: func(ctx context.Context) error {
			// Signal the whole in-container process tree rooted at the
			// matched command, not just the top process. npm (and similar
			// wrappers) spawn the actual long-running server — e.g. the Vite
			// dev server — as a child that does not receive npm's signal, so
			// signalling only the parent orphans it and it keeps holding its
			// port. pkill matches by pattern and would miss those children.
			// Always disable TTY: this is a fire-and-forget cleanup command.
			killArgs := append(d.composeArgs("exec", "-T", "web"), "sh", "-c", killTreeScript(pattern))
			killCmd := exec.CommandContext(ctx, "docker", killArgs...)
			killCmd.Dir = projectRoot
			_ = killCmd.Run()

			if cmd.Process != nil {
				_ = cmd.Process.Signal(syscall.SIGINT)
			}

			return nil
		},
	}
}

// killTreeScript builds a POSIX-sh snippet that SIGINTs every process whose
// command line matches pattern together with all of its descendants.
func killTreeScript(pattern string) string {
	// pgrep -f matches against the whole command line, so this very `sh -c`
	// script (which embeds the pattern) matches itself; skip our own PID ($$),
	// or kill_tree would terminate the cleanup shell before the real targets.
	return "kill_tree() { for c in $(pgrep -P \"$1\" 2>/dev/null); do kill_tree \"$c\"; done; kill -INT \"$1\" 2>/dev/null; }; " +
		"for p in $(pgrep -f " + shellSingleQuote(pattern) + " 2>/dev/null); do [ \"$p\" = \"$$\" ] && continue; kill_tree \"$p\"; done"
}

// shellSingleQuote wraps s in single quotes safely for embedding in an sh -c
// script.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (d *DockerExecutor) StartEnvironment(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "docker", d.composeArgs("up", "-d", "--remove-orphans")...)
	cmd.Dir = d.projectRoot

	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, output)
	}

	return nil
}

func (d *DockerExecutor) StopEnvironment(ctx context.Context, opts StopOptions) error {
	downArgs := d.composeArgs("down")
	if opts.RemoveVolumes {
		downArgs = append(downArgs, "--volumes")
	}

	cmd := exec.CommandContext(ctx, "docker", downArgs...)
	cmd.Dir = d.projectRoot

	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, output)
	}

	// The database is gone, so drop install.lock too: the worker and
	// scheduler start once it exists and would otherwise run against the
	// empty database.
	if opts.RemoveVolumes {
		if err := os.Remove(filepath.Join(d.projectRoot, "install.lock")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cannot remove install.lock: %w", err)
		}
	}

	return nil
}

func (d *DockerExecutor) EnvironmentStatus(ctx context.Context) (bool, error) {
	cmd := exec.CommandContext(ctx, "docker", d.composeArgs("ps", "--status=running", "-q")...)
	cmd.Dir = d.projectRoot

	output, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("checking environment status: %w", err)
	}

	return len(strings.TrimSpace(string(output))) > 0, nil
}

func (d *DockerExecutor) baseArgs(ctx context.Context) []string {
	args := d.composeArgs("exec")

	// Keep -T unless the caller opted into a TTY via WithTTY (interactive
	// project console). TUI, CI, and piped usage stay non-interactive.
	if !wantsTTY(ctx) {
		args = append(args, "-T")
	}

	// When the web service runs as the mapped host user (see the compose
	// user: directive derived from system.ProjectUserSpec), that UID has no
	// passwd entry inside the image, so HOME is unset and tools like npm and
	// composer fall back to / and fail with EACCES. Point HOME at a writable
	// path, mirroring system.DockerRunUserArgs for the raw composer run.
	if system.ProjectUserSpec(d.projectRoot) != "" {
		args = append(args, "-e", "HOME=/tmp")
	}

	for k, v := range d.env {
		args = append(args, "-e", fmt.Sprintf("%s=%s", k, v))
	}

	args = append(args, "--workdir", d.containerWorkdir())

	args = append(args, "web")

	return args
}
