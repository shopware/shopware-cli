package dev

import (
	"context"
	"strings"

	"charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"

	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/proxy"
	"github.com/shopware/shopware-cli/internal/shop/install"
	"github.com/shopware/shopware-cli/internal/tui"
)

func newInstallProgress() progress.Model {
	return progress.New(
		progress.WithColors(tui.BrandColor),
		progress.WithWidth(tui.PhaseCardWidth-15),
		progress.WithoutPercentage(),
	)
}

func (m *Model) checkContainersRunning() tea.Cmd {
	ctx := m.commandContext()
	projectRoot := m.projectRoot
	return func() tea.Msg {
		running := composeServiceSet(ctx, projectRoot, "ps", "--services", "--status=running")
		if len(running) == 0 {
			return m.needStartMsg()
		}

		// Treat the stack as already up only when every service the compose
		// file defines is running. A service that was just added to
		// compose.yaml (e.g. the messenger worker when the admin worker is
		// disabled) is not running yet, so fall through to a start and let
		// `up -d` reconcile the newcomers instead of jumping to the dashboard.
		defined := composeServiceSet(ctx, projectRoot, "config", "--services")
		if !allRunning(defined, running) {
			return m.needStartMsg()
		}

		return dockerAlreadyRunningMsg{}
	}
}

// checkPorts probes for host-port conflicts and requests a container start
// when none are found.
func (m *Model) checkPorts() tea.Cmd {
	return func() tea.Msg { return m.needStartMsg() }
}

// needStartMsg probes the host ports the compose file will publish before a
// container start. Probe errors are ignored so `docker compose up` surfaces
// real failures itself.
func (m *Model) needStartMsg() tea.Msg {
	if env := m.dockerEnvironment(); env != nil {
		if conflicts := env.PortConflicts(m.commandContext()); len(conflicts) > 0 {
			return portConflictMsg{
				conflicts: conflicts,
			}
		}
	}

	return dockerNeedStartMsg{}
}

// allRunning reports whether every service in defined is present in running.
// An empty defined set (e.g. when the compose config could not be read) imposes
// no constraint and is considered satisfied.
func allRunning(defined, running map[string]struct{}) bool {
	for name := range defined {
		if _, ok := running[name]; !ok {
			return false
		}
	}

	return true
}

// composeServiceSet runs a docker compose command that prints one service name
// per line (e.g. `config --services` or `ps --services`) and returns the names
// as a set. It returns nil when the command fails, so callers treat an
// undeterminable list as "no constraint".
func composeServiceSet(ctx context.Context, projectRoot string, args ...string) map[string]struct{} {
	output, err := composeCommand(ctx, projectRoot, args...).Output()
	if err != nil {
		return nil
	}

	set := map[string]struct{}{}
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			set[name] = struct{}{}
		}
	}

	return set
}

func (m *Model) checkShopwareInstalled() tea.Cmd {
	ctx := m.commandContext()
	exec := m.executor
	projectRoot := m.projectRoot
	return func() tea.Msg {
		if !install.IsInstalled(ctx, exec, projectRoot) {
			return shopwareNotInstalledMsg{}
		}
		return shopwareInstalledMsg{}
	}
}

func (m *Model) runShopwareInstall() tea.Cmd {
	ctx := m.commandContext()
	e := m.executor
	projectRoot := m.projectRoot
	language := m.install.language
	currency := m.install.currency
	username := m.install.Username()
	password := m.install.Password()

	ch := make(chan string, tui.StreamBufferSize)
	m.dockerOutChan = ch

	doneCmd := func() tea.Msg {
		resume, err := install.MarkPending(projectRoot)
		if err != nil {
			close(ch)
			return shopwareInstallDoneMsg{
				source: ch,
				err:    err,
			}
		}

		env := map[string]string{
			"INSTALL_LOCALE":         language,
			"INSTALL_CURRENCY":       currency,
			"INSTALL_ADMIN_USERNAME": username,
			"INSTALL_ADMIN_PASSWORD": password,
		}
		if resume {
			env[install.ForceReinstallEnv] = "1"
		}
		output, err := streamInstall(ctx, e.WithEnv(env), ch)
		msg := shopwareInstallDoneMsg{
			source: ch,
			output: output,
			err:    err,
		}
		if err == nil {
			msg.clearErr = install.ClearPending(projectRoot)
		}
		return msg
	}

	return tea.Batch(readFromChan(ch), doneCmd)
}

func streamInstall(ctx context.Context, execr executor.Executor, ch chan<- string) ([]string, error) {
	defer close(ch)

	lines, err := tui.DrainCmdOutput(execr.PHPCommand(ctx, "vendor/bin/shopware-deployment-helper", "run").Cmd, ch, true)
	return lines, err
}

func (m *Model) readNextDockerOutput() tea.Cmd {
	ch := m.dockerOutChan
	if ch == nil {
		return nil
	}
	return readFromChan(ch)
}

func readFromChan(ch <-chan string) tea.Cmd {
	return tui.ReadLineCmd(ch,
		func(line string) tea.Msg {
			return dockerOutputLineMsg{
				source: ch,
				line:   line,
			}
		},
		dockerOutputDoneMsg{
			source: ch,
		},
	)
}

func runComposeCommand(ctx context.Context, projectRoot string, args []string, resultFn func(output []string, err error) tea.Msg) (outChan <-chan string, outputCmd tea.Cmd, doneCmd tea.Cmd) {
	lineChan := make(chan string, tui.StreamBufferSize)

	doneCmd = func() tea.Msg {
		cmd := composeCommand(ctx, projectRoot, args...)
		output, err := tui.DrainCmdOutput(cmd, lineChan, false)
		close(lineChan)
		return resultFn(output, err)
	}

	return lineChan, readFromChan(lineChan), doneCmd
}

func (m *Model) startContainers() tea.Cmd {
	m.telemetry.beginDockerStart()
	ch, outputCmd, doneCmd := runComposeCommand(
		m.commandContext(),
		m.projectRoot,
		[]string{"up", "-d"},
		func(output []string, err error) tea.Msg {
			return dockerStartedMsg{
				err:    err,
				output: output,
			}
		},
	)
	m.dockerOutChan = ch
	return tea.Batch(outputCmd, doneCmd)
}

// fixPortConflicts allocates a random free host port for every conflicting
// port, rewrites compose.yaml and persists the overrides to the local config
// override file. The shared model config is only replaced on the update
// thread once both writes succeeded, so a failed write cannot leave
// compose.yaml, the local override and the in-memory config diverged.
func (m *Model) fixPortConflicts() tea.Cmd {
	conflicts := m.portConflicts
	cfg := m.config
	projectRoot := m.projectRoot
	configPath := m.configPath
	proxyFallback := m.proxyFallback
	ctx := m.commandContext()
	return func() tea.Msg {
		updated, overrides, err := proxy.ApplyRandomPorts(ctx, projectRoot, configPath, cfg, proxyFallback, conflicts)
		if err != nil {
			return portFixDoneMsg{
				err: err,
			}
		}

		return portFixDoneMsg{
			config:    updated,
			overrides: overrides,
		}
	}
}

func (m *Model) restartContainersForConfig() tea.Cmd {
	m.telemetry.beginConfigRestart()
	ctx := m.commandContext()
	projectRoot := m.projectRoot
	cfg := m.config
	proxyFallback := m.proxyFallback
	return func() tea.Msg {
		env, err := proxy.NewEnvironment(projectRoot, cfg, proxyFallback)
		if err == nil {
			err = env.WriteCompose()
		}
		// A changed PHP version selects another image, whose CA bundle must
		// exist before the containers mount it.
		if err == nil && env.ProxyHost() != "" {
			err = ensureCABundle(ctx, env.WebImage())
		}
		if err != nil {
			return configRestartDoneMsg{
				err: err,
			}
		}
		output, err := composeCommand(ctx, projectRoot, "up", "-d").CombinedOutput()
		return configRestartDoneMsg{
			err:    err,
			output: strings.Split(string(output), "\n"),
		}
	}
}

// ensureCABundle builds the combined CA bundle a proxied project mounts for image.
func ensureCABundle(ctx context.Context, image string) error {
	caPath, err := proxy.CACertPath()
	if err != nil {
		return err
	}

	_, err = proxy.EnsureContainerCABundle(ctx, image, caPath)
	return err
}

func (m *Model) stopContainers() tea.Cmd {
	// Stopping happens on the way out — it must still work when the command
	// context was already cancelled by a signal.
	ch, outputCmd, doneCmd := runComposeCommand(
		m.cleanupContext(),
		m.projectRoot,
		[]string{"down"},
		func(_ []string, err error) tea.Msg {
			return dockerStoppedMsg{
				err: err,
			}
		},
	)
	m.dockerOutChan = ch
	return tea.Batch(outputCmd, doneCmd)
}
