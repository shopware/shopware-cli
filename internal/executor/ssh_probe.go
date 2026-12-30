package executor

import (
	"bufio"
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
)

// sshProbeTimeout bounds the complete SSH probe, including remote PHP startup
// and wrappers after the TCP/SSH handshake succeeds.
var sshProbeTimeout = 30 * time.Second

// SSHProbe reports what a single non-interactive SSH connection found on the
// target of an ssh environment.
type SSHProbe struct {
	// Connected is true once a command ran on the remote host.
	Connected bool
	Duration  time.Duration
	// Error holds the ssh client's message when the connection failed.
	Error string
	// DeploymentPHP is true when PHP runs through sudo as ssh.become_user.
	// It is checked even before the first rollout.
	DeploymentPHP bool
	// PHP reports whether the SSH login can run PHP in the project directory,
	// or in the login directory before the first rollout.
	PHP bool

	// ParentDirectory is true when the parent of ssh.directory exists. A
	// deployment target has only that before its first rollout.
	ParentDirectory bool
	// Directory is true when ssh.directory exists on the remote host. The
	// remaining fields are only checked inside that directory.
	Directory        bool
	Console          bool
	Logs             bool
	DeploymentHelper bool
}

// ProbeSSH connects to the resolved single-host SSH configuration and inspects
// the project directory. It never prompts: password and passphrase prompts
// would block callers that show progress, so authentication has to work
// through keys or the ssh agent.
func ProbeSSH(ctx context.Context, cfg *shop.EnvironmentSSHConfig) SSHProbe {
	s := &SSHExecutor{
		host:         cfg.Host,
		user:         cfg.User,
		port:         cfg.Port,
		directory:    cfg.Directory,
		identityFile: cfg.IdentityFile,
		phpBinary:    cfg.PHPBinary,
		phpArgs:      cfg.PHPArgs,
	}

	probeCtx, cancel := context.WithTimeout(ctx, sshProbeTimeout)
	defer cancel()

	args := append(s.sshArgs(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-T", "--", s.target(), s.probeScript(cfg.BecomeUser))
	cmd := system.CommandContext(probeCtx, "ssh", args...)
	logCmd(ctx, cmd)

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	duration := time.Since(start)

	if err != nil {
		var msg string
		if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
			msg = "ssh probe timed out"
		} else {
			msg = strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
		}
		return SSHProbe{Duration: duration, Error: msg}
	}

	probe := parseSSHProbe(stdout.String())
	probe.Duration = duration
	if !probe.Connected {
		probe.Error = strings.TrimSpace(stderr.String())
	}

	return probe
}

// probeScript prints one key per line for everything it finds. It always
// exits zero, so a non-zero ssh status means the connection itself failed.
func (s *SSHExecutor) probeScript(becomeUser string) string {
	commands := []string{"echo connected"}
	if becomeUser != "" {
		commands = append(commands, s.deploymentPHP(becomeUser, "-r", "exit(0);")+" >/dev/null 2>&1 && echo deployment-php")
	}
	checkPHP := s.quotedPHP() + " -r 'exit(0);' >/dev/null 2>&1 && echo php"
	commands = append(commands,
		checkPHP,
		"test -d "+system.ShellQuoteArg(path.Dir(s.directory))+" && echo parent-directory",
		"cd "+system.ShellQuoteArg(s.directory)+" 2>/dev/null || exit 0",
		"echo directory",
	)
	// For relative paths the project check supersedes the login result.
	if strings.Contains(s.php(), "/") && !path.IsAbs(s.php()) {
		commands = append(commands, checkPHP+" || echo project-php-missing")
	}
	commands = append(commands,
		"test -f bin/console && echo console",
		"test -d var/log && echo logs",
		"test -x vendor/bin/shopware-deployment-helper && echo deployment-helper",
		"exit 0",
	)
	return strings.Join(commands, "; ")
}

func parseSSHProbe(output string) SSHProbe {
	var probe SSHProbe

	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		switch strings.TrimSpace(scanner.Text()) {
		case "connected":
			probe.Connected = true
		case "parent-directory":
			probe.ParentDirectory = true
		case "directory":
			probe.Directory = true
		case "php":
			probe.PHP = true
		case "project-php-missing":
			probe.PHP = false
		case "deployment-php":
			probe.DeploymentPHP = true
		case "console":
			probe.Console = true
		case "logs":
			probe.Logs = true
		case "deployment-helper":
			probe.DeploymentHelper = true
		}
	}

	return probe
}
