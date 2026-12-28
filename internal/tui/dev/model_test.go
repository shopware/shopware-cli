package dev

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dockerpkg "github.com/shopware/shopware-cli/internal/docker"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/internal/tui/app"
	"github.com/shopware/shopware-cli/internal/tui/picker"
	"github.com/shopware/shopware-cli/internal/tui/prompt"
)

// newTestModel returns a Model with the minimum fields populated to drive
// dashboard-phase key dispatch tests without nil-deref panics. The model is
// attached to an app shell so overlay pushes have a host; assert on open
// overlays with topOverlay.
func newTestModel(t *testing.T) Model {
	t.Helper()
	m := Model{
		phase:       phaseDashboard,
		overview:    NewOverviewModel(t.Context(), "local", "http://localhost:8000", "", "", "/tmp/project", nil, nil),
		instance:    NewInstanceModel(t.Context(), "/tmp/project", false),
		configTab:   NewConfigModel(nil, nil),
		watchers:    make(map[string]*watcherHandle),
		projectRoot: "/tmp/project",
		config:      &shop.Config{},
	}
	m.host = app.New(app.Options{
		DisableDefaultKeys: true,
	})
	return m
}

// topOverlay returns the overlay the model pushed onto its shell, or nil.
func topOverlay(m Model) app.Overlay {
	return m.host.(*app.App).TopOverlay()
}

func keyRune(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: r,
		Text: string(r),
	})
}

func keyCtrl(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: r,
		Mod:  tea.ModCtrl,
	})
}

func keySpecial(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: code,
	})
}

func keyShiftTabMsg() tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
		Mod:  tea.ModShift,
	})
}

func TestNew_InitializesFields(t *testing.T) {
	cfg := &shop.Config{
		URL: "http://example.test",
	}
	env := &shop.EnvironmentConfig{}
	opts := Options{
		ProjectRoot: "/tmp/x",
		Config:      cfg,
		EnvConfig:   env,
		Executor:    nil,
	}
	// Executor is nil — call Type via interface would panic, so this is a
	// guarded smoke: New dereferences opts.Executor.Type(). Skip if that's
	// the case. We construct a real local executor instead.
	exec := &executor.LocalExecutor{}
	opts.Executor = exec
	m := New(t.Context(), opts)

	assert.Equal(t, tabOverview, m.activeTab)
	assert.False(t, m.dockerMode)
	assert.NotNil(t, m.watchers)
	assert.Empty(t, m.watchers)
	assert.Equal(t, phaseDashboard, m.phase)
}

func TestNewMigrationWizard_StartsInMigrationWizardPhase(t *testing.T) {
	cfg := &shop.Config{}
	opts := Options{
		ProjectRoot: t.TempDir(),
		Config:      cfg,
		EnvConfig:   &shop.EnvironmentConfig{},
		Executor:    &executor.LocalExecutor{},
	}
	m := NewMigrationWizard(t.Context(), opts)
	assert.Equal(t, phaseMigrationWizard, m.phase)
	assert.True(t, m.dockerMode)
}

func TestInit_MigrationWizardPhaseReturnsNil(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseMigrationWizard
	assert.Nil(t, m.Init())
}

func TestUpdateKeyPress_PhaseStarting_QuitKey(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseStarting

	_, cmd := m.Update(keyRune('q'))
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestUpdateKeyPress_PhaseStarting_LTogglesLogs(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseStarting
	m.dockerShowLogs = false

	updated, _ := m.Update(keyRune('l'))
	assert.True(t, updated.(Model).dockerShowLogs)

	updated, _ = updated.(Model).Update(keyRune('l'))
	assert.False(t, updated.(Model).dockerShowLogs)
}

func TestUpdateKeyPress_PhaseStarting_OtherKeyIgnored(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseStarting

	updated, cmd := m.Update(keyRune('x'))
	assert.Nil(t, cmd)
	assert.False(t, updated.(Model).dockerShowLogs)
}

func TestUpdateKeyPress_PhaseStopping_CtrlCQuits(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseStopping

	_, cmd := m.Update(keyCtrl('c'))
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestUpdateKeyPress_PhaseInstalling_LTogglesLogs(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstalling
	m.installProg.showLogs = false

	updated, _ := m.Update(keyRune('l'))
	assert.True(t, updated.(Model).installProg.showLogs)
}

func TestUpdateKeyPress_PhaseInstalling_QuitKey(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstalling

	_, cmd := m.Update(keyRune('q'))
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestUpdateKeyPress_PhaseInstallFailed_QuitKey(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstallFailed

	_, cmd := m.Update(keyRune('q'))
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestUpdateKeyPress_PhaseInstallFailed_QuitDockerModeOpensConfirm(t *testing.T) {
	for _, key := range []tea.KeyPressMsg{keyRune('q'), keyCtrl('c')} {
		m := newTestModel(t)
		m.phase = phaseInstallFailed
		m.dockerMode = true

		updated, cmd := m.Update(key)
		um := updated.(Model)
		_, ok := topOverlay(um).(*prompt.Overlay)
		assert.True(t, ok, "containers started for the install must not be left behind silently")
		assert.Nil(t, cmd, "stop confirm has no init cmd")
		assert.Equal(t, phaseInstallFailed, um.phase, "the failure screen stays behind the prompt")
	}
}

func TestHandleStopConfirmResult_FromInstallFailedScreen(t *testing.T) {
	// Cancel returns to the failure card so the user can still retry.
	m := newTestModel(t)
	m.phase = phaseInstallFailed
	m.dockerMode = true
	updated, cmd := m.handleStopConfirmResult(prompt.ResultMsg{
		ID:     stopConfirmID,
		Choice: stopConfirmCancel,
	})
	assert.Equal(t, phaseInstallFailed, updated.(Model).phase)
	assert.Nil(t, cmd)

	// Keeping the containers exits right away.
	m = newTestModel(t)
	m.phase = phaseInstallFailed
	m.dockerMode = true
	_, cmd = m.handleStopConfirmResult(prompt.ResultMsg{
		ID:     stopConfirmID,
		Choice: stopConfirmQuit,
	})
	require.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)

	// Stopping them shows the stopping phase instead of quitting outright.
	m = newTestModel(t)
	m.phase = phaseInstallFailed
	m.dockerMode = true
	updated, cmd = m.handleStopConfirmResult(prompt.ResultMsg{
		ID:     stopConfirmID,
		Choice: stopConfirmStop,
	})
	assert.Equal(t, phaseStopping, updated.(Model).phase)
	assert.NotNil(t, cmd)
}

func TestUpdateKeyPress_PhaseInstallFailed_LTogglesLogs(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstallFailed
	m.installProg.showLogs = false

	updated, _ := m.Update(keyRune('l'))
	assert.True(t, updated.(Model).installProg.showLogs)

	updated, _ = updated.(Model).Update(keyRune('l'))
	assert.False(t, updated.(Model).installProg.showLogs)
}

func TestUpdateKeyPress_PhaseInstallFailed_NavigatesActions(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstallFailed

	updated, _ := m.updateInstallFailed(keySpecial(tea.KeyLeft))
	assert.Equal(t, installFailureActionRestart, updated.(Model).installProg.action)

	updated, _ = updated.(Model).updateInstallFailed(keySpecial(tea.KeyRight))
	assert.Equal(t, installFailureActionCancel, updated.(Model).installProg.action)

	updated, _ = updated.(Model).updateInstallFailed(keySpecial(tea.KeyTab))
	assert.Equal(t, installFailureActionCancel, updated.(Model).installProg.action)

	updated, _ = updated.(Model).updateInstallFailed(keyShiftTabMsg())
	assert.Equal(t, installFailureActionRestart, updated.(Model).installProg.action)
}

func TestUpdateKeyPress_PhaseInstallFailed_RestartRunsFullInstall(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstallFailed
	m.executor = executor.NewLocalWithConfig(m.projectRoot, &shop.EnvironmentConfig{}, m.config)
	m.overlayLines = []string{"output from failed attempt"}
	m.installProg = installProgress{
		currentStep: 4,
		done:        true,
		showLogs:    true,
		failure: &installFailure{
			category: installFailureMigration,
		},
	}
	m.install.language = "de-DE"
	m.install.currency = "EUR"
	m.install.SetUsername("admin")
	m.install.SetPassword("shopware")

	updated, cmd := m.updateInstallFailed(keySpecial(tea.KeyEnter))
	final := updated.(Model)

	assert.Equal(t, phaseInstalling, final.phase)
	assert.Empty(t, final.overlayLines)
	assert.Nil(t, final.installProg.failure)
	assert.Zero(t, final.installProg.currentStep)
	assert.False(t, final.installProg.showLogs)
	assert.False(t, final.installProg.done)
	assert.Equal(t, installFailureActionRestart, final.installProg.action)
	assert.NotNil(t, final.dockerOutChan)
	assert.NotNil(t, cmd)
	assert.Equal(t, "de-DE", final.install.language)
	assert.Equal(t, "admin", final.install.Username())
}

func TestUpdateKeyPress_PhaseInstallFailed_CancelOpensDashboard(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)
	m.phase = phaseInstallFailed
	m.overlayLines = []string{"output from failed attempt"}
	m.installProg = installProgress{
		showLogs: true,
		failure: &installFailure{
			category: installFailureMigration,
		},
		action: installFailureActionCancel,
	}

	updated, cmd := m.updateInstallFailed(keySpecial(tea.KeyEnter))
	final := updated.(Model)

	assert.Equal(t, phaseDashboard, final.phase)
	assert.Empty(t, final.overlayLines)
	assert.Nil(t, final.dockerOutChan)
	assert.Nil(t, final.installProg.failure)
	assert.False(t, final.installProg.showLogs)
	assert.NotNil(t, cmd)
	assert.Equal(t, 1, sessionStarts(*events))
}

func TestUpdateInstallStepAsk_SkipOpensDashboard(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)
	m.phase = phaseInstallPrompt
	m.install.confirmYes = false

	updated, cmd := m.updateInstallStepAsk(keySpecial(tea.KeyEnter))

	assert.Equal(t, phaseDashboard, updated.(Model).phase)
	assert.NotNil(t, cmd)
	assert.Equal(t, 1, sessionStarts(*events))
}

func TestUpdateKeyPress_PhaseTask_DoneTransitionsToDashboard(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseTask
	m.task = tui.NewTask("Building...")
	m.task, _ = m.task.Update(tui.TaskDoneMsg{})

	updated, cmd := m.Update(keyRune('x'))
	assert.Nil(t, cmd)
	um := updated.(Model)
	assert.Equal(t, phaseDashboard, um.phase)
	assert.False(t, um.task.Done(), "task state is reset on dismissal")
}

func TestUpdateKeyPress_PhaseTask_NotDoneQuitOnQ(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseTask
	m.task = tui.NewTask("Building...")

	_, cmd := m.Update(keyRune('q'))
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestUpdateKeyPress_PhaseTask_NotDoneOtherKeyIgnored(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseTask
	m.task = tui.NewTask("Building...")

	updated, cmd := m.Update(keyRune('x'))
	assert.Nil(t, cmd)
	assert.Equal(t, phaseTask, updated.(Model).phase)
}

func TestUpdateKeyPress_PhaseInstallPrompt_Routed(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstallPrompt

	// Ctrl+C in install prompt should quit (per updateInstallPrompt)
	_, cmd := m.Update(keyCtrl('c'))
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestUpdateKeyPress_PhaseMigrationWizard_RoutesToMigrationWizard(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseMigrationWizard
	m.migrationWizard = newMigrationWizard("")
	// Welcome step: Enter with confirmYes=true advances to admin user step
	m.migrationWizard.confirmYes = true

	updated, _ := m.Update(keySpecial(tea.KeyEnter))
	assert.Equal(t, migrationStepAdminUser, updated.(Model).migrationWizard.step)
}

func TestUpdateDashboardKeys_CtrlPOpensPalette(t *testing.T) {
	m := newTestModel(t)

	updated, cmd := m.Update(keyCtrl('p'))
	um := updated.(Model)
	_, ok := topOverlay(um).(*commandPalette)
	assert.True(t, ok)
	assert.NotNil(t, cmd)
}

func TestUpdateDashboardKeys_DigitSwitchesTabs(t *testing.T) {
	m := newTestModel(t)

	updated, _ := m.Update(keyRune('2'))
	assert.Equal(t, tabInstance, updated.(Model).activeTab)

	updated, _ = updated.(Model).Update(keyRune('3'))
	assert.Equal(t, tabConfig, updated.(Model).activeTab)

	updated, _ = updated.(Model).Update(keyRune('1'))
	assert.Equal(t, tabOverview, updated.(Model).activeTab)
}

func TestUpdateDashboardKeys_TabCyclesForward(t *testing.T) {
	m := newTestModel(t)
	assert.Equal(t, tabOverview, m.activeTab)

	updated, _ := m.Update(keySpecial(tea.KeyTab))
	assert.Equal(t, tabInstance, updated.(Model).activeTab)

	updated, _ = updated.(Model).Update(keySpecial(tea.KeyTab))
	assert.Equal(t, tabConfig, updated.(Model).activeTab)

	updated, _ = updated.(Model).Update(keySpecial(tea.KeyTab))
	assert.Equal(t, tabOverview, updated.(Model).activeTab)
}

func TestUpdateDashboardKeys_ShiftTabCyclesBackward(t *testing.T) {
	m := newTestModel(t)

	updated, _ := m.Update(keyShiftTabMsg())
	assert.Equal(t, tabConfig, updated.(Model).activeTab)

	updated, _ = updated.(Model).Update(keyShiftTabMsg())
	assert.Equal(t, tabInstance, updated.(Model).activeTab)
}

func TestUpdateDashboardKeys_QuitWhenNotDockerQuits(t *testing.T) {
	m := newTestModel(t)
	m.dockerMode = false

	_, cmd := m.Update(keyRune('q'))
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestUpdateDashboardKeys_QuitDockerModeOpensConfirm(t *testing.T) {
	m := newTestModel(t)
	m.dockerMode = true

	updated, cmd := m.Update(keyRune('q'))
	um := updated.(Model)
	_, ok := topOverlay(um).(*prompt.Overlay)
	assert.True(t, ok)
	assert.Nil(t, cmd, "stop confirm has no init cmd")
}

func TestUpdateDashboardKeys_CtrlCDockerModeOpensConfirm(t *testing.T) {
	m := newTestModel(t)
	m.dockerMode = true

	updated, _ := m.Update(keyCtrl('c'))
	um := updated.(Model)
	_, ok := topOverlay(um).(*prompt.Overlay)
	assert.True(t, ok)
}

func TestUpdateConfigTab_EnterOnSaveWritesConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := &shop.Config{
		URL: "http://localhost:8000",
	}
	m := newTestModel(t)
	m.config = cfg
	m.projectRoot = dir
	m.configPath = filepath.Join(dir, ".shopware-project.yml")
	m.activeTab = tabConfig
	m.configTab = NewConfigModel(cfg, nil)
	m.configTab.cursor = fieldSave
	m.configTab.modified = true
	m.configTab.phpVersion = 0

	updated, _ := m.Update(keySpecial(tea.KeyEnter))
	um := updated.(Model)
	assert.True(t, um.configTab.saved)
	assert.False(t, um.configTab.modified)
	assert.NoError(t, um.configTab.err)

	// File should exist on disk
	_, statErr := os.Stat(filepath.Join(dir, ".config/shopware-project.yml"))
	assert.NoError(t, statErr)
}

func TestUpdateConfigTab_EnterOnSaveWritesExistingConfigInOriginalLocation(t *testing.T) {
	dir := t.TempDir()

	err := os.WriteFile(
		filepath.Join(dir, ".shopware-project.yml"),
		[]byte("compatibility_date: \"2026-02-11\"\nphp_version: \"8.5\"\ndocker:\n    php:\n        version: \"8.5\"\nenvironments:\n    local:\n        type: local\n        url: http://localhost:8000\n"),
		0o644,
	)
	assert.NoError(t, err)

	cfg, err := shop.ReadConfig(t.Context(), filepath.Join(dir, ".shopware-project.yml"), false)
	assert.NoError(t, err)

	m := newTestModel(t)
	m.config = cfg
	m.projectRoot = dir
	m.configPath = filepath.Join(dir, ".shopware-project.yml")
	m.activeTab = tabConfig
	m.configTab = NewConfigModel(cfg, nil)
	assert.Equal(t, indexOf(phpVersions, "8.5", defaultPHPVersionIndex), m.configTab.phpVersion)

	m.configTab.cursor = fieldSave
	m.configTab.modified = true
	m.configTab.phpVersion = 1 // change php version

	updated, _ := m.Update(keySpecial(tea.KeyEnter))
	um := updated.(Model)
	assert.True(t, um.configTab.saved)
	assert.False(t, um.configTab.modified)
	assert.NoError(t, um.configTab.err)

	// should not be saved in original location
	_, statErr := os.Stat(filepath.Join(dir, ".config/shopware-project.yml"))
	assert.Error(t, statErr, "existing config shouldn't be written back in different location")

	// config should be updated on disk
	written, err := os.ReadFile(filepath.Join(dir, ".shopware-project.yml"))
	require.NoError(t, err)
	assert.Contains(t, string(written), phpVersions[um.configTab.phpVersion])

	// the local override belongs next to the legacy config, not in the working directory
	assert.FileExists(t, filepath.Join(dir, ".shopware-project.local.yml"))
	assert.NoFileExists(t, ".local")
}

func TestUpdateConfigTab_EnterOnSaveFailureSetsErr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod-based unwritable directory not reliable on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root — chmod will not produce write failure")
	}
	dir := t.TempDir()
	assert.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	cfg := &shop.Config{}
	m := newTestModel(t)
	m.config = cfg
	m.projectRoot = dir
	m.configPath = filepath.Join(dir, ".shopware-project.yml")
	m.activeTab = tabConfig
	m.configTab = NewConfigModel(cfg, nil)
	m.configTab.cursor = fieldSave
	m.configTab.modified = true

	updated, _ := m.Update(keySpecial(tea.KeyEnter))
	um := updated.(Model)
	assert.Error(t, um.configTab.err)
	assert.False(t, um.configTab.saved)
}

func TestUpdateConfigTab_EnterOnPickerFieldOpensModal(t *testing.T) {
	m := newTestModel(t)
	m.activeTab = tabConfig
	m.configTab.cursor = fieldPHPVersion

	updated, cmd := m.Update(keySpecial(tea.KeyEnter))
	um := updated.(Model)
	_, ok := topOverlay(um).(*picker.Overlay)
	assert.True(t, ok)
	assert.NotNil(t, cmd)
}

func TestExecuteCommand_TabRouting(t *testing.T) {
	m := newTestModel(t)

	updated, _ := m.executeCommand("tab-instance")
	assert.Equal(t, tabInstance, updated.(Model).activeTab)

	updated, _ = updated.(Model).executeCommand("tab-config")
	assert.Equal(t, tabConfig, updated.(Model).activeTab)

	updated, _ = updated.(Model).executeCommand("tab-overview")
	assert.Equal(t, tabOverview, updated.(Model).activeTab)
}

func TestExecuteCommand_QuitNonDockerReturnsTeaQuit(t *testing.T) {
	m := newTestModel(t)
	m.dockerMode = false

	_, cmd := m.executeCommand("quit")
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestExecuteCommand_QuitDockerOpensStopConfirm(t *testing.T) {
	m := newTestModel(t)
	m.dockerMode = true

	updated, cmd := m.executeCommand("quit")
	um := updated.(Model)
	assert.Nil(t, cmd, "stop confirm has no init cmd")
	_, ok := topOverlay(um).(*prompt.Overlay)
	assert.True(t, ok)
}

func TestExecuteCommand_AdminWatchStartSetsStarting(t *testing.T) {
	m := newTestModel(t)
	m.overview.adminWatchRunning = false
	m.overview.adminWatchStarting = false

	updated, cmd := m.executeCommand("admin-watch-start")
	um := updated.(Model)
	assert.True(t, um.overview.adminWatchStarting)
	assert.NotNil(t, cmd)
}

func TestExecuteCommand_AdminWatchStartNoOpWhenRunning(t *testing.T) {
	m := newTestModel(t)
	m.overview.adminWatchRunning = true

	updated, cmd := m.executeCommand("admin-watch-start")
	um := updated.(Model)
	assert.False(t, um.overview.adminWatchStarting)
	assert.Nil(t, cmd)
}

func TestExecuteCommand_AdminWatchStopClearsRunning(t *testing.T) {
	m := newTestModel(t)
	m.overview.adminWatchRunning = true
	m.watchers[watcherAdmin] = &watcherHandle{}

	updated, cmd := m.executeCommand("admin-watch-stop")
	um := updated.(Model)
	assert.False(t, um.overview.adminWatchRunning)
	assert.NotNil(t, cmd)
	// stopWatcher deletes the entry from the map
	_, exists := um.watchers[watcherAdmin]
	assert.False(t, exists)
}

func TestStopWatcher_RemovesFromMapAndEmitsMsg(t *testing.T) {
	m := newTestModel(t)
	// Use a nil process entry so cmd() doesn't try to Stop a real exec.Cmd.
	m.watchers["test-watcher"] = nil

	cmd := m.stopWatcher("test-watcher")
	_, exists := m.watchers["test-watcher"]
	assert.False(t, exists, "watcher entry must be removed from map")
	assert.NotNil(t, cmd)

	msg := cmd()
	wm, ok := msg.(watcherStoppedMsg)
	assert.True(t, ok, "cmd should produce watcherStoppedMsg, got %T", msg)
	assert.Equal(t, "test-watcher", wm.name)
}

func TestStopWatcher_NoEntryStillEmitsMsg(t *testing.T) {
	m := newTestModel(t)

	cmd := m.stopWatcher("missing")
	msg := cmd()
	wm, ok := msg.(watcherStoppedMsg)
	assert.True(t, ok)
	assert.Equal(t, "missing", wm.name)
}

func TestMergeLocalProfilerSecrets_NilSrcIsNoOp(t *testing.T) {
	dst := &shop.Config{
		Docker: &shop.ConfigDocker{
			PHP: &shop.ConfigDockerPHP{
				Version: "8.4",
			},
		},
	}
	mergeLocalProfilerSecrets(dst, nil)
	assert.Equal(t, "8.4", dst.Docker.PHP.Version)
}

func TestMergeLocalProfilerSecrets_NilDockerOrPHPIsNoOp(t *testing.T) {
	dst := &shop.Config{
		Docker: &shop.ConfigDocker{
			PHP: &shop.ConfigDockerPHP{
				Version: "8.4",
			},
		},
	}

	mergeLocalProfilerSecrets(dst, &shop.Config{})
	assert.Equal(t, "8.4", dst.Docker.PHP.Version)
	assert.Empty(t, dst.Docker.PHP.BlackfireServerID)

	mergeLocalProfilerSecrets(dst, &shop.Config{
		Docker: &shop.ConfigDocker{},
	})
	assert.Empty(t, dst.Docker.PHP.BlackfireServerID)
}

func TestMergeLocalProfilerSecrets_CopiesAllSecrets(t *testing.T) {
	dst := &shop.Config{}
	src := &shop.Config{
		Docker: &shop.ConfigDocker{
			PHP: &shop.ConfigDockerPHP{
				BlackfireServerID:    "bf-id",
				BlackfireServerToken: "bf-token",
				TidewaysAPIKey:       "tw-key",
			},
		},
	}
	mergeLocalProfilerSecrets(dst, src)
	assert.NotNil(t, dst.Docker)
	assert.NotNil(t, dst.Docker.PHP)
	assert.Equal(t, "bf-id", dst.Docker.PHP.BlackfireServerID)
	assert.Equal(t, "bf-token", dst.Docker.PHP.BlackfireServerToken)
	assert.Equal(t, "tw-key", dst.Docker.PHP.TidewaysAPIKey)
}

func TestMergeLocalProfilerSecrets_EmptySrcValuesDoNotOverwriteDst(t *testing.T) {
	dst := &shop.Config{
		Docker: &shop.ConfigDocker{
			PHP: &shop.ConfigDockerPHP{
				BlackfireServerID: "existing",
			},
		},
	}
	src := &shop.Config{
		Docker: &shop.ConfigDocker{
			PHP: &shop.ConfigDockerPHP{
				BlackfireServerID:    "",
				BlackfireServerToken: "new-token",
			},
		},
	}
	mergeLocalProfilerSecrets(dst, src)
	assert.Equal(t, "existing", dst.Docker.PHP.BlackfireServerID)
	assert.Equal(t, "new-token", dst.Docker.PHP.BlackfireServerToken)
}

func TestView_DoesNotPanicForEachPhase(t *testing.T) {
	ctx := app.Context{
		Width:      120,
		Height:     40,
		MainHeight: 36,
	}
	phases := []phase{
		phaseDashboard,
		phaseStarting,
		phaseStopping,
		phaseInstallPrompt,
		phaseInstalling,
		phaseInstallFailed,
		phaseTask,
		phaseMigrationWizard,
		phasePortConflict,
	}
	for _, p := range phases {
		m := newTestModel(t)
		m.width = 120
		m.height = 40
		m.phase = p
		if p == phaseMigrationWizard {
			m.migrationWizard = newMigrationWizard("")
		}
		if p == phaseStarting || p == phaseStopping {
			m.dockerSpinner = tui.NewBrandSpinner()
		}
		if p == phaseInstalling {
			m.installProg.spinner = tui.NewBrandSpinner()
			m.installProg.progress = newInstallProgress()
		}
		if p == phasePortConflict {
			m.portConflicts = []dockerpkg.PortConflict{
				{
					Service:  dockerpkg.ServiceWeb,
					Endpoint: dockerpkg.PortHTTP,
					Label:    "Shop (Caddy)",
					HostPort: 8000,
				},
			}
		}

		var view string
		assert.NotPanics(t, func() {
			view = m.View(ctx)
			_ = m.chromeHeader(ctx)
			_ = m.chromeFooter(ctx)
		}, "phase %d", p)
		if p == phasePortConflict {
			assert.Contains(t, view, "Ports already in use")
			assert.Contains(t, view, "Shop (Caddy)")
			assert.Contains(t, view, "8000")
		}
	}
}

func TestView_InstallFailedShowsHeadlineAndActions(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstallFailed
	m.installProg.failure = &installFailure{
		category:    installFailureDatabaseConnection,
		failingStep: "system:install",
	}

	card := m.renderInstallFailed()
	plain := strings.Join(strings.Fields(ansi.Strip(card)), " ")
	assert.Contains(t, card, "Installation failed")
	assert.Contains(t, card, "The installation process failed because an error occurred.")
	assert.Contains(t, plain, "Toggle the logs with l to inspect details.")
	assert.Contains(t, card, "Restart Installation")
	assert.Contains(t, card, "Cancel")
}

func TestView_InstallFailedToggledLogsShowOverlay(t *testing.T) {
	m := newTestModel(t)
	m.phase = phaseInstallFailed
	m.installProg.showLogs = true
	m.installProg.failure = &installFailure{
		category:    installFailureDatabaseConnection,
		failingStep: "system:install",
	}
	for range 40 {
		m.overlayLines = append(m.overlayLines, strings.Repeat("deployment-helper output ", 6))
	}
	m.overlayLines = append(m.overlayLines, "SQLSTATE boom")

	view := m.View(app.Context{
		Width:      100,
		Height:     30,
		MainHeight: 26,
	})
	assert.Contains(t, view, "SQLSTATE boom")
	assert.Contains(t, view, "Installation failed")
	assert.Contains(t, view, "Restart Installation")
	assert.Contains(t, view, "Cancel")
}

func TestView_ZeroSizeDoesNotPanic(t *testing.T) {
	m := newTestModel(t)
	assert.NotPanics(t, func() {
		_ = m.View(app.Context{})
	})
}

func TestView_StopConfirmOverlayRenders(t *testing.T) {
	m := newTestModel(t)
	m.dockerMode = true

	updated, _ := m.Update(keyCtrl('c'))
	um := updated.(Model)

	overlay := topOverlay(um)
	assert.NotNil(t, overlay)
	assert.NotPanics(t, func() {
		_ = overlay.View(120, 40)
	})
}

func TestSaveMigrationWizard_PersistsConfigToDisk(t *testing.T) {
	dir := t.TempDir()
	m := newTestModel(t)
	m.projectRoot = dir
	m.config = &shop.Config{}
	m.migrationWizard = newMigrationWizard(dir)
	m.migrationWizard.step = migrationStepReview

	updated, _ := m.saveMigrationWizard()
	um := updated.(Model)
	assert.NoError(t, um.migrationWizard.err)
	assert.Equal(t, migrationStepDone, um.migrationWizard.step)
	_, err := os.Stat(filepath.Join(dir, ".config/shopware-project.yml"))
	assert.NoError(t, err)
}

func TestSaveMigrationWizard_FailedWriteSetsErr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod-based unwritable directory not reliable on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root — chmod will not produce write failure")
	}
	dir := t.TempDir()
	assert.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	m := newTestModel(t)
	m.projectRoot = dir
	m.config = &shop.Config{}
	m.migrationWizard = newMigrationWizard("")

	updated, _ := m.saveMigrationWizard()
	um := updated.(Model)
	assert.Error(t, um.migrationWizard.err)
	assert.Equal(t, migrationStepDone, um.migrationWizard.step)
}

// TestUpdateChildren_KeyOnlyReachesActiveTab guards against keypresses meant for
// one tab leaking into the hidden tabs' handlers. With the Logs tab active,
// pressing Enter must not run the Overview tab's activate() logic.
func TestUpdateChildren_KeyOnlyReachesActiveTab(t *testing.T) {
	m := newTestModel(t)
	m.activeTab = tabInstance
	// Overview cursor sits on the Admin watcher (0); an Enter leaking through
	// would flip adminWatchStarting.
	m.overview.cursor = 0

	updated, _ := m.updateChildren(keySpecial(tea.KeyEnter))
	um := updated.(Model)

	assert.False(t, um.overview.adminWatchStarting, "Enter on the Logs tab must not activate the Overview watcher")
}

// TestUpdateChildren_KeyReachesActiveOverview confirms the active tab still
// receives its keys after the routing change.
func TestUpdateChildren_KeyReachesActiveOverview(t *testing.T) {
	m := newTestModel(t)
	m.activeTab = tabOverview
	m.overview.cursor = 0 // Admin watcher

	updated, cmd := m.updateChildren(keySpecial(tea.KeyEnter))
	um := updated.(Model)

	assert.True(t, um.overview.adminWatchStarting, "Enter on the Overview tab must activate the Admin watcher")
	assert.NotNil(t, cmd)
}

// TestStartStorefrontWatchRequest_OpensPicker verifies the Overview tab delegates
// storefront-watch start to the parent so the sales-channel picker resolves the
// theme/domain, instead of starting with empty options.
func TestStartStorefrontWatchRequest_OpensPicker(t *testing.T) {
	m := newTestModel(t)
	m.activeTab = tabOverview
	m.executor = &executor.LocalExecutor{}
	m.overview.cursor = 1 // Storefront watcher

	// Enter on the storefront row should emit startStorefrontWatchRequestMsg.
	updated, cmd := m.updateChildren(keySpecial(tea.KeyEnter))
	m = updated.(Model)
	if assert.NotNil(t, cmd) {
		_, ok := cmd().(startStorefrontWatchRequestMsg)
		assert.True(t, ok, "storefront activation must request the picker, not start directly")
	}
	assert.False(t, m.overview.sfWatchStarting, "watcher must not be marked starting before the picker resolves")

	// The parent handling that request opens the picker overlay.
	updated, _ = m.Update(startStorefrontWatchRequestMsg{})
	m = updated.(Model)
	_, ok := topOverlay(m).(*salesChannelPicker)
	assert.True(t, ok, "parent must open the sales-channel picker on the request")
}

func TestView_WindowTitlePerPhase(t *testing.T) {
	cases := []struct {
		phase     phase
		wantTitle string
	}{
		{phaseDashboard, "[project] · Overview"},
		{phaseStarting, "[project] · Starting..."},
		{phaseStopping, "[project] · Stopping"},
		{phaseInstallPrompt, "[project] · Install"},
		{phaseInstalling, "[project] · Installing..."},
		{phaseInstallFailed, "[project] · Installation failed"},
		{phaseMigrationWizard, "[project] · Setup"},
		{phasePortConflict, "[project] · Port conflict"},
	}

	for _, tc := range cases {
		m := newTestModel(t)
		m.projectRoot = "/tmp/project"
		m.phase = tc.phase

		assert.Equal(t, tc.wantTitle, m.windowTitle(), "phase %d", tc.phase)
	}
}

type devEvent struct {
	name string
	tags map[string]string
}

// captureDevEvents replaces the tracking seam and returns the recorded events.
func captureDevEvents(t *testing.T) *[]devEvent {
	t.Helper()
	original, originalNow := trackEvent, trackEventNow
	t.Cleanup(func() { trackEvent, trackEventNow = original, originalNow })

	events := &[]devEvent{}
	record := func(name string, tags map[string]string) {
		*events = append(*events, devEvent{
			name: name,
			tags: tags,
		})
	}
	trackEvent, trackEventNow = record, record
	return events
}

// sessionStarts returns how many session_start events were recorded.
func sessionStarts(events []devEvent) int {
	count := 0
	for _, event := range events {
		if event.name == tracking.EventDevSessionStart {
			count++
		}
	}
	return count
}

func TestDashboardSendsSessionStartAndEnd(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)

	m.startDashboard()
	m.Update(keyRune('q'))

	require.Len(t, *events, 2)
	start, end := (*events)[0], (*events)[1]
	assert.Equal(t, tracking.EventDevSessionStart, start.name)
	assert.Equal(t, tracking.EventDevSession, end.name)
}

func TestExitResultNamesHowTheProgramEnded(t *testing.T) {
	for _, tt := range []struct {
		name   string
		runErr error
		want   string
	}{
		{
			name:   "sigterm",
			runErr: nil,
			want:   "terminated",
		},
		{
			name:   "external sigint",
			runErr: fmt.Errorf("%w: %w", tea.ErrProgramKilled, tea.ErrInterrupted),
			want:   "interrupted",
		},
		{
			name:   "recovered panic",
			runErr: fmt.Errorf("%w: %w", tea.ErrProgramKilled, tea.ErrProgramPanic),
			want:   "panic",
		},
		{
			name:   "lost terminal",
			runErr: fmt.Errorf("%w: %w", tea.ErrProgramKilled, errors.New("read /dev/stdin: input/output error")),
			want:   "error",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, exitResult(tt.runErr))
		})
	}
}

func TestReportExitEndsAnOpenSessionOnce(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)

	// SIGTERM ends the program without Update, so Run returns nil and quit paths never ran.
	m.startDashboard()
	m.reportExit(nil)
	m.reportExit(nil)

	require.Len(t, *events, 2)
	end := (*events)[1]
	assert.Equal(t, tracking.EventDevSession, end.name)
	assert.Equal(t, "terminated", end.tags[tracking.TagResult])
}

func TestReportExitAlsoEndsTheRunningTask(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)

	m.startDashboard()
	m.telemetry.beginTask("cache-clear")
	m.reportExit(nil)

	require.Len(t, *events, 3)
	assert.Equal(t, tracking.EventDevAction, (*events)[1].name)
	assert.Equal(t, tracking.ResultCancelled, (*events)[1].tags[tracking.TagResult])
	assert.Equal(t, "terminated", (*events)[2].tags[tracking.TagResult])
}

func TestPanicWhileStoppingContainersSendsOneEnd(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.dockerMode = true
	m.telemetry = newTelemetryState(true)

	m.startDashboard()
	updated, _ := m.handleStopConfirmResult(prompt.ResultMsg{
		ID:     stopConfirmID,
		Choice: stopConfirmStop,
	})
	updated.(Model).reportExit(fmt.Errorf("%w: %w", tea.ErrProgramKilled, tea.ErrProgramPanic))

	require.Len(t, *events, 2)
	assert.Equal(t, "stop_containers", (*events)[1].tags[tracking.TagResult])
}

func TestReportExitAfterANormalQuitSendsNothing(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)

	m.startDashboard()
	m.Update(keyRune('q'))
	m.reportExit(nil)

	require.Len(t, *events, 2)
	assert.Equal(t, "quit", (*events)[1].tags[tracking.TagResult])
}

func TestLateDashboardStartAfterQuitSendsNoStart(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)

	// The user quits while a slow install check is running; its result then opens the dashboard.
	m.Update(keyRune('q'))
	m.startDashboard()

	require.Len(t, *events, 1)
	assert.Equal(t, tracking.EventDevSession, (*events)[0].name)
}

func TestWatcherPrepFailureReportsTheStep(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)

	updated, _ := m.updateWatcherMsg(watcherStartedMsg{
		name:    watcherAdmin,
		handle:  &watcherHandle{},
		proxied: true,
	})
	m = updated.(Model)
	stepErr := &extension.WatcherStepError{
		Step: extension.WatcherStepFeatureDump,
		Err:  errors.New("exit status 1"),
	}
	updated, _ = m.updateWatcherMsg(watcherRunningMsg{
		name: watcherAdmin,
		err:  fmt.Errorf("starting admin watcher: %w", stepErr),
	})
	m = updated.(Model)

	require.Len(t, *events, 1)
	assert.Equal(t, tracking.EventDevWatcher, (*events)[0].name)
	tags := (*events)[0].tags
	assert.Equal(t, "prep_failed", tags[tracking.TagResult])
	assert.Equal(t, "feature_dump", tags[tracking.TagFailedStep])
	assert.Equal(t, "preparing", tags[tracking.TagPhase])
	assert.Equal(t, "true", tags[tracking.TagProxied])
	assert.False(t, m.overview.adminWatchStarting)
}

func TestWatcherPhasesFollowTheLifecycle(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)

	updated, _ := m.updateWatcherMsg(watcherStartedMsg{
		name:   watcherAdmin,
		handle: &watcherHandle{},
	})
	m = updated.(Model)
	updated, _ = m.updateWatcherMsg(watcherRunningMsg{
		name: watcherAdmin,
	})
	m = updated.(Model)
	assert.Equal(t, "starting", m.telemetry.watcherRuns[watcherAdmin].phase)

	updated, _ = m.updateWatcherMsg(watcherProbeMsg{
		name:  watcherAdmin,
		url:   "http://127.0.0.1:1",
		ready: true,
	})
	m = updated.(Model)
	updated, _ = m.updateWatcherMsg(logDoneMsg{
		source: watcherAdmin,
	})
	m = updated.(Model)

	require.Len(t, *events, 1)
	assert.Equal(t, "crashed", (*events)[0].tags[tracking.TagResult])
	assert.Equal(t, "running", (*events)[0].tags[tracking.TagPhase])
	assert.False(t, m.overview.adminWatchRunning)
}

func TestStopWhilePreparingReportsUserStopped(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)

	updated, _ := m.updateWatcherMsg(watcherStartedMsg{
		name:   watcherAdmin,
		handle: &watcherHandle{},
	})
	m = updated.(Model)
	m.overview.adminWatchStarting = true

	updated, cmd := m.executeCommand("admin-watch-stop")
	m = updated.(Model)
	require.NotNil(t, cmd, "the palette's stop entry works while the watcher prepares")
	_, isTracked := m.watchers[watcherAdmin]
	assert.False(t, isTracked)

	// The cancelled preparation reports back, but the run was already counted.
	_, _ = m.updateWatcherMsg(watcherRunningMsg{
		name: watcherAdmin,
		err:  context.Canceled,
	})

	require.Len(t, *events, 1)
	assert.Equal(t, "user_stopped", (*events)[0].tags[tracking.TagResult])
	assert.Equal(t, "preparing", (*events)[0].tags[tracking.TagPhase])
}

func TestQuitDuringTaskReportsRunningWatchers(t *testing.T) {
	events := captureDevEvents(t)
	m := newTestModel(t)
	m.telemetry = newTelemetryState(false)
	updated, _ := m.updateWatcherMsg(watcherStartedMsg{
		name:   watcherAdmin,
		handle: &watcherHandle{},
	})
	m = updated.(Model)
	m.phase = phaseTask
	m.telemetry.beginTask("cache-clear")

	_, cmd := m.Update(keyRune('q'))

	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd())
	names := make([]string, 0, len(*events))
	for _, e := range *events {
		names = append(names, e.name)
	}
	assert.Contains(t, names, tracking.EventDevAction)
	assert.Contains(t, names, tracking.EventDevWatcher)
	assert.Contains(t, names, tracking.EventDevSession)
	assert.Empty(t, m.watchers, "the watchers are stopped")
}

func TestWatcherProbeStopsWithAReasonAfterTheDeadline(t *testing.T) {
	m := newTestModel(t)
	m.watchers[watcherAdmin] = &watcherHandle{}
	m.overview.adminWatchRunning = true

	updated, cmd := m.updateWatcherMsg(watcherProbeMsg{
		name: watcherAdmin,
		url:  "http://127.0.0.1:1",
	})
	assert.NotNil(t, cmd, "an unanswered probe within the deadline keeps polling")
	assert.NotContains(t, updated.(Model).overview.renderWatchers(), "not responding")

	updated, cmd = m.updateWatcherMsg(watcherProbeMsg{
		name:    watcherAdmin,
		url:     "http://127.0.0.1:1",
		failure: "connection refused",
	})
	assert.Nil(t, cmd, "polling must stop once the deadline has passed")

	view := updated.(Model).overview.renderWatchers()
	assert.Contains(t, view, "not responding")
	assert.Contains(t, view, "connection refused")
}

func TestCapturesMouse_OnlyWhereTheWheelScrolls(t *testing.T) {
	m := newTestModel(t)
	assert.True(t, m.capturesMouse(), "overview scrolls with the wheel")

	m.activeTab = tabInstance
	assert.True(t, m.capturesMouse(), "instance logs scroll with the wheel")

	m.activeTab = tabConfig
	assert.False(t, m.capturesMouse(), "config tab has no wheel target")

	m.activeTab = tabOverview
	m.phase = phaseInstallFailed
	assert.False(t, m.capturesMouse(), "phase screens leave text selectable")
}
