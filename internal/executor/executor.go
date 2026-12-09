package executor

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	adminSdk "github.com/shopware/shopware-cli/internal/admin-api"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/logging"
)

var ErrNotSupported = errors.New("operation not supported by this executor")

const (
	TypeDocker     = "docker"
	TypeLocal      = "local"
	TypeSSH        = "ssh"
	TypeSymfonyCLI = "symfony-cli"
)

// StopOptions configures how the development environment is stopped.
type StopOptions struct {
	// RemoveVolumes also removes the named volumes declared in the compose
	// file, deleting all data stored in them.
	RemoveVolumes bool
}

type Executor interface {
	ConsoleCommand(ctx context.Context, args ...string) *Process
	ComposerCommand(ctx context.Context, args ...string) *Process
	PHPCommand(ctx context.Context, args ...string) *Process
	NPMCommand(ctx context.Context, args ...string) *Process
	// Command runs a program in the project directory of the environment:
	// locally, inside the web container, or on the remote host. Which programs
	// exist and how they behave differs between the environments (GNU, BSD on
	// macOS, BusyBox), so callers must stick to sh and POSIX utilities and stay
	// portable. It exists for the file transfer of project import and export
	// and is likely to be replaced by a filesystem abstraction, e.g. like
	// Shopware's Flysystem. Prefer the purpose-specific methods for anything
	// else.
	Command(ctx context.Context, name string, args ...string) *Process
	// AvailableLogFiles lists the .log files in the project's var/log
	// directory, most recently modified first.
	AvailableLogFiles(ctx context.Context) ([]LogFile, error)
	// GetLog streams the last lines of a var/log file to w, following new
	// output when follow is true. It blocks until the stream ends or ctx is
	// cancelled; cancellation (e.g. Ctrl-C while following) is not an error.
	GetLog(ctx context.Context, file string, lines int, follow bool, w io.Writer) error
	NormalizePath(hostPath string) string
	Type() string
	WithEnv(env map[string]string) Executor
	WithRelDir(relDir string) Executor
	StartEnvironment(ctx context.Context) error
	StopEnvironment(ctx context.Context, opts StopOptions) error
	EnvironmentStatus(ctx context.Context) (bool, error)
	AdminAPIClient(ctx context.Context) (*adminSdk.Client, error)
	// ShopConfig returns the project config with the selected environment's
	// url and admin_api applied.
	ShopConfig() *shop.Config
	// DatabaseConnection returns credentials to reach the project database
	// from the host machine.
	DatabaseConnection(ctx context.Context, endpoints ...DatabaseEndpoint) (*DatabaseConnection, error)
}

func adminAPIClient(ctx context.Context, cfg *shop.Config, envCfg *shop.EnvironmentConfig) (*adminSdk.Client, error) {
	if cfg == nil {
		return nil, errors.New("the Admin API requires a shop configuration")
	}

	effective := *cfg
	if envCfg != nil {
		if envCfg.URL != "" {
			effective.URL = envCfg.URL
		}
		if envCfg.AdminApi != nil {
			effective.AdminApi = envCfg.AdminApi
		}
	}

	return shop.NewShopClient(ctx, &effective)
}

type allowBinCIKey struct{}

type allocateTTYKey struct{}

// WithTTY requests a TTY for docker compose exec (no -T). Use this for
// interactive console usage so Symfony keeps ANSI colors and prompts.
func WithTTY(ctx context.Context) context.Context {
	return context.WithValue(ctx, allocateTTYKey{}, true)
}

func wantsTTY(ctx context.Context) bool {
	v, ok := ctx.Value(allocateTTYKey{}).(bool)
	return ok && v
}

func AllowBinCI(ctx context.Context) context.Context {
	return context.WithValue(ctx, allowBinCIKey{}, true)
}

func IsBinCIAllowed(ctx context.Context) bool {
	_, ok := ctx.Value(allowBinCIKey{}).(bool)
	return ok && isCI()
}

var isCI = sync.OnceValue(func() bool {
	return os.Getenv("CI") != ""
})

func consoleCommandName(ctx context.Context) string {
	if IsBinCIAllowed(ctx) {
		return "bin/ci"
	}
	return "bin/console"
}

func resolveDir(projectRoot, relDir string) string {
	if relDir == "" {
		return projectRoot
	}

	return filepath.Join(projectRoot, relDir)
}

func applyDir(dir string, cmd *exec.Cmd) {
	if dir != "" {
		cmd.Dir = dir
	}
}

func logCmd(ctx context.Context, cmd *exec.Cmd) {
	logging.FromContext(ctx).Debugf("Exec: %s (dir: %s)", strings.Join(cmd.Args, " "), cmd.Dir)
}

func mergeEnv(base, extra map[string]string) map[string]string {
	merged := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		merged[k] = v
	}
	for k, v := range extra {
		merged[k] = v
	}
	return merged
}
