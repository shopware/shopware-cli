package upgrade

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/shyim/go-version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	backend "github.com/shopware/shopware-cli/internal/shop/upgrade"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui/app"
)

func key(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: code,
		Text: string(code),
	})
}

func specialKey(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: code,
	})
}

func ctrlC() tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: 'c',
		Mod:  tea.ModCtrl,
	})
}

// wizard bundles the hosted app with the model for state assertions.
type wizard struct {
	*app.Harness
	m *Model
}

func newTestWizard(t *testing.T) *wizard {
	t.Helper()
	shell, m := newAppWithModel(t.Context(), Options{
		ProjectRoot: "/projects/acme-shop",
		EnvName:     "local",
	})
	h := &app.Harness{
		App: shell,
	}
	h.Send(tea.WindowSizeMsg{
		Width:  110,
		Height: 34,
	})
	return &wizard{
		Harness: h,
		m:       m,
	}
}

func (w *wizard) view(t *testing.T) string {
	t.Helper()
	return ansi.Strip(w.View())
}

func testReadiness(blocked bool) backend.Readiness {
	state := backend.StateOK
	if blocked {
		state = backend.StateFail
	}
	return backend.Readiness{
		CurrentVersion: version.Must(version.NewVersion("6.6.10.3")),
		Checks: []backend.ReadinessCheck{
			{
				ID:    "repository",
				Label: "Repository",
				Value: "acme-shop",
				State: backend.StateOK,
			},
			{
				ID:       "git-clean",
				Label:    "Git working tree clean",
				Value:    "yes",
				State:    state,
				Blocking: true,
			},
		},
		Extensions: []backend.InstalledExtension{
			{
				Name:            "SwagDemo",
				Package:         "swag/demo",
				Version:         "2.0.0",
				ComposerManaged: true,
			},
		},
	}
}

func testCatalog() *backend.Catalog {
	return &backend.Catalog{
		Current: version.Must(version.NewVersion("6.6.10.3")),
		Options: []backend.VersionOption{
			{
				Version:     version.Must(version.NewVersion("6.7.11.0")),
				Tag:         "recommended",
				SupportType: "active",
			},
			{
				Version:     version.Must(version.NewVersion("6.7.10.0")),
				SupportType: "active",
			},
			{
				Version:     version.Must(version.NewVersion("6.6.10.19")),
				Tag:         "latest 6.6 patch",
				SupportType: "security",
			},
		},
		Recommended: 0,
		LatestPatch: 2,
	}
}

// wizardAtCheck returns a wizard on panel 2 with checks and catalog loaded.
func wizardAtCheck(t *testing.T, blocked bool) *wizard {
	t.Helper()
	w := newTestWizard(t)
	w.Send(specialKey(tea.KeyEnter)) // Begin upgrade
	w.Send(checksDoneMsg{
		readiness: testReadiness(blocked),
	})
	w.Send(catalogLoadedMsg{
		catalog: testCatalog(),
	})
	return w
}

func TestIntroPanel(t *testing.T) {
	w := newTestWizard(t)

	content := w.view(t)
	assert.Contains(t, content, "Upgrade Shopware to a newer version")
	assert.Contains(t, content, "Check project readiness")
	assert.Contains(t, content, "Begin upgrade")
	assert.Contains(t, content, "acme-shop")
	assert.Contains(t, content, "local")

	cmd := w.Send(specialKey(tea.KeyEnter))
	assert.Equal(t, panelCheck, w.m.panel)
	assert.NotNil(t, cmd, "entering the check panel starts the readiness checks")

	assert.Equal(t, "Upgrade · acme-shop", w.App.View().WindowTitle)
}

func TestIntroCancelQuits(t *testing.T) {
	w := newTestWizard(t)
	w.Send(specialKey(tea.KeyRight))
	w.Send(specialKey(tea.KeyRight))
	cmd := w.Send(specialKey(tea.KeyEnter))
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd(), "Cancel quits the program")
}

func TestIntroShiftTabMovesBackToBegin(t *testing.T) {
	w := newTestWizard(t)
	w.Send(specialKey(tea.KeyRight))
	w.Send(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
		Mod:  tea.ModShift,
	}))
	assert.Equal(t, 0, w.m.intro.button)
}

func TestPrepareLoadingIncludesPHPInfo(t *testing.T) {
	running, reachable := true, true
	resolved := backend.ResolveResult{
		OK: true,
	}
	state := prepareState{
		envRunning: &running,
		packagist:  &reachable,
		resolve:    &resolved,
		compatDone: true,
		phpDone:    false,
	}

	assert.True(t, state.loading())
	state.phpDone = true
	assert.False(t, state.loading())
}

func TestNarrowRightColumnAndNilRunEventsAreSafe(t *testing.T) {
	w := newTestWizard(t)
	assert.Zero(t, w.m.rightColumnWidth(1000))
	assert.IsType(t, runClosedMsg{}, readRunEventCmd(nil)())
}

func TestCtrlCQuitsOutsideRunPanel(t *testing.T) {
	w := newTestWizard(t)
	cmd := w.Send(ctrlC())
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd())
}

func TestCheckPanelReady(t *testing.T) {
	w := wizardAtCheck(t, false)

	content := w.view(t)
	assert.Contains(t, content, "Check project + choose Shopware version")
	assert.Contains(t, content, "Git working tree clean")
	assert.Contains(t, content, "Project is ready. Choose a Shopware version next.")
	assert.Contains(t, content, "6.7.11.0")
	assert.Contains(t, content, "recommended")
	assert.Contains(t, content, "latest 6.6 patch")
	assert.Contains(t, content, "Choose another supported version…")
	assert.Contains(t, content, "Shopware 6.6.10.3", "header shows the current version")

	require.NotNil(t, w.m.check.target())
	assert.Equal(t, "6.7.11.0", w.m.check.target().Version.String(), "recommended is preselected")
}

func TestCheckPanelBlocked(t *testing.T) {
	w := wizardAtCheck(t, true)

	content := w.view(t)
	assert.Contains(t, content, "BLOCKED")
	assert.Contains(t, content, "Fix the blocking checks")

	// Continue must not advance while blocked.
	w.Send(specialKey(tea.KeyEnter))
	assert.Equal(t, panelCheck, w.m.panel)
}

func TestCheckPanelRecheck(t *testing.T) {
	w := wizardAtCheck(t, true)

	cmd := w.Send(key('r'))
	assert.True(t, w.m.check.loading)
	assert.NotNil(t, cmd)
}

func TestVersionPickerOverlay(t *testing.T) {
	w := wizardAtCheck(t, false)

	// Move the cursor to "Choose another supported version…" and open it.
	w.Send(specialKey(tea.KeyDown), specialKey(tea.KeyDown))
	w.Send(specialKey(tea.KeyEnter))
	require.True(t, w.App.OverlayOpen())

	content := w.view(t)
	assert.Contains(t, content, "Select a supported Shopware version")
	assert.Contains(t, content, "Current project: Shopware 6.6.10.3")
	assert.Contains(t, content, "6.7.10.0")
	assert.Contains(t, content, "Shopware CLI", "branding header stays visible behind the overlay")

	// Choose the second entry. Deliver the picker's result message directly —
	// resolving further commands would execute the real preparation batch.
	w.Send(specialKey(tea.KeyDown))
	cmd := w.Send(specialKey(tea.KeyEnter))
	require.NotNil(t, cmd)
	w.Send(cmd())

	assert.False(t, w.App.OverlayOpen())
	require.NotNil(t, w.m.check.target())
	assert.Equal(t, "6.7.10.0", w.m.check.target().Version.String())
	assert.Equal(t, panelPrepare, w.m.panel, "confirming in the picker continues to the prepare panel")
}

func TestVersionPickerEscCloses(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyDown), specialKey(tea.KeyDown))
	w.Send(specialKey(tea.KeyEnter))
	require.True(t, w.App.OverlayOpen())

	cmd := w.Send(specialKey(tea.KeyEscape))
	require.NotNil(t, cmd)
	w.SendCmd(cmd)
	assert.False(t, w.App.OverlayOpen())
	// Navigation and the dismissed picker never touched the selection.
	require.NotNil(t, w.m.check.target())
	assert.Equal(t, "6.7.11.0", w.m.check.target().Version.String(), "closing without picking keeps the previous selection")
}

func TestCheckPanelCursorDoesNotChangeSelection(t *testing.T) {
	w := wizardAtCheck(t, false)

	// Navigate across all rows: the ◉ stays on the recommended version until
	// a row is activated with Enter.
	w.Send(specialKey(tea.KeyDown), specialKey(tea.KeyDown))
	require.NotNil(t, w.m.check.target())
	assert.Equal(t, "6.7.11.0", w.m.check.target().Version.String())

	content := w.view(t)
	assert.Contains(t, content, "◉ 6.7.11.0")
	assert.Contains(t, content, "> ○ Choose another supported version…")

	// Enter on a version row selects it (and continues).
	w.Send(specialKey(tea.KeyUp))
	w.Send(specialKey(tea.KeyEnter))
	assert.Equal(t, "6.6.10.19", w.m.check.target().Version.String())
	assert.Equal(t, panelPrepare, w.m.panel)
}

// wizardAtPrepare returns a wizard on panel 3 with the given extension results.
func wizardAtPrepare(t *testing.T, results []backend.ExtensionResult, resolveOK bool) *wizard {
	t.Helper()
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter)) // Continue
	require.Equal(t, panelPrepare, w.m.panel)

	gen := w.m.prepareGen
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK:     resolveOK,
			Report: "report",
		},
	})
	w.Send(compatDoneMsg{
		gen:     gen,
		results: results,
	})
	w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})
	return w
}

func TestPrepareIgnoresSupersededResults(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	staleGen := w.m.prepareGen

	// Back out and start a new preparation run: results still in flight from
	// the first run must not populate the new state.
	w.Send(specialKey(tea.KeyEscape))
	require.Equal(t, panelCheck, w.m.panel)
	w.Send(specialKey(tea.KeyEnter)) // Continue again
	require.Equal(t, panelPrepare, w.m.panel)
	require.NotEqual(t, staleGen, w.m.prepareGen)

	w.Send(compatDoneMsg{
		gen:     staleGen,
		results: []backend.ExtensionResult{blockedResult()},
	})
	assert.False(t, w.m.prepare.compatDone, "stale compat results are dropped")
	assert.Empty(t, w.m.prepare.results)

	w.Send(resolveDoneMsg{
		gen: staleGen,
		result: backend.ResolveResult{
			OK: true,
		},
	})
	assert.Nil(t, w.m.prepare.resolve, "stale resolve results are dropped")
}

func okResult() backend.ExtensionResult {
	return backend.ExtensionResult{
		Extension: backend.InstalledExtension{
			Name:            "SwagDemo",
			Package:         "swag/demo",
			Version:         "2.0.0",
			ComposerManaged: true,
		},
		Status:    backend.ExtOK,
		Available: "2.0.0",
	}
}

func blockedResult() backend.ExtensionResult {
	return backend.ExtensionResult{
		Extension: backend.InstalledExtension{
			Name:            "AcmeERPConnector",
			Package:         "acme/erp",
			Version:         "3.2.0",
			ComposerManaged: true,
		},
		Status: backend.ExtBlocked,
		Detail: "No released version of this extension is compatible.",
	}
}

func TestPreparePanelReady(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)

	content := w.view(t)
	assert.Contains(t, content, "Prepare upgrade")
	assert.Contains(t, content, "6.6.10.3 → 6.7.11.0", "title bar shows the version path")
	assert.Contains(t, content, "READY")
	assert.Contains(t, content, "Packagist reachable")
	assert.Contains(t, content, "Composer can resolve this upgrade")
	assert.Contains(t, content, "SwagDemo")
	assert.Contains(t, content, "2.0.0 -> 2.0.0")

	w.Send(key('c'))
	assert.Equal(t, panelReview, w.m.panel, "continue is allowed when ready")
}

func TestPreparePanelDeploymentHelperHintOnlyWhenMissing(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	assert.NotContains(t, w.view(t), "add shopware/deployment-helper",
		"no hint when the helper is already required")

	w.m.check.readiness.Checks = append(w.m.check.readiness.Checks, backend.ReadinessCheck{
		ID:    "deployment-helper",
		Label: "Deployment Helper workflow ready",
		Value: "no",
		State: backend.StateWarn,
	})
	assert.Contains(t, w.view(t), "add shopware/deployment-helper")
}

func TestPreparePanelEnterOnContinueButton(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)

	// Moving past the last extension row focuses the Continue button.
	w.Send(specialKey(tea.KeyDown))
	assert.Equal(t, 1, w.m.prepare.cursor)
	w.Send(specialKey(tea.KeyEnter))
	assert.Equal(t, panelReview, w.m.panel, "enter on the focused Continue button continues")
}

func TestPreparePanelLeftRightFocusesButton(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{blockedResult(), okResult()}, true)
	w.Send(specialKey(tea.KeyDown)) // second queue row
	assert.Equal(t, 1, w.m.prepare.cursor)

	// Right jumps to the Continue button in the right column.
	w.Send(specialKey(tea.KeyRight))
	assert.Equal(t, 2, w.m.prepare.cursor, "right focuses the Continue button")

	// Left returns to the previously selected queue row.
	w.Send(specialKey(tea.KeyLeft))
	assert.Equal(t, 1, w.m.prepare.cursor, "left restores the queue selection")

	w.Send(specialKey(tea.KeyRight))
	w.Send(specialKey(tea.KeyEnter))
	assert.Equal(t, panelReview, w.m.panel, "enter on the right-focused button continues")
}

func TestPreparePanelEmptyQueueEnterContinues(t *testing.T) {
	w := wizardAtPrepare(t, nil, true)

	content := w.view(t)
	assert.Contains(t, content, "No extensions found.")
	assert.Contains(t, content, "> ", "the Continue button is focused from the start")

	w.Send(specialKey(tea.KeyEnter))
	assert.Equal(t, panelReview, w.m.panel, "enter continues immediately when there is no queue")
}

func TestPreparePanelEnterDoesNotContinueWhenBlocked(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{blockedResult()}, false)

	w.Send(specialKey(tea.KeyDown))
	w.Send(specialKey(tea.KeyEnter))
	assert.Equal(t, panelPrepare, w.m.panel, "a focused but unready Continue button does nothing")
}

func TestPrepareResolveFailureShowsConflictInline(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter))
	require.Equal(t, panelPrepare, w.m.panel)

	gen := w.m.prepareGen
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(compatDoneMsg{
		gen:     gen,
		results: []backend.ExtensionResult{okResult()},
	})
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK:     false,
			Report: "Loading composer repositories\nProblem 1\n    - shopware/core 6.7.11.0 conflicts with swag/demo 2.0.0",
		},
	})
	assert.False(t, w.m.prepare.reportRequested, "the report waits for the remaining preparation results")

	cmd := w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})
	require.NotNil(t, cmd, "once every result arrived, the failure report is written")

	// The solver's conflict summary replaces the extension queue.
	content := w.view(t)
	assert.Contains(t, content, "Composer conflict")
	assert.Contains(t, content, "conflicts with swag/demo")
	assert.NotContains(t, content, "Extension queue")

	// Once the report is written, its location is surfaced too (the status
	// strip may truncate the path to the frame width).
	w.Send(reportWrittenMsg{
		path: "/projects/acme-shop/.shopware-cli/upgrade/report.md",
	})
	content = w.view(t)
	assert.Contains(t, content, "Report: .shopware-cli")
	assert.Contains(t, content, "Full output: .shopware-cli/upgrade/report.md")
}

func TestPrepareResolveFailureLongOutputKeepsReportLink(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter))

	gen := w.m.prepareGen
	report := strings.TrimSuffix(strings.Repeat("conflict line\n", 100), "\n")
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(compatDoneMsg{
		gen:     gen,
		results: nil,
	})
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK:     false,
			Report: report,
		},
	})
	w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})
	w.Send(reportWrittenMsg{
		path: "/projects/acme-shop/.shopware-cli/upgrade/report.md",
	})

	content := w.view(t)
	assert.Contains(t, content, "earlier output lines omitted")
	assert.Contains(t, content, "Full output: .shopware-cli/upgrade/report.md",
		"the report link must survive output longer than the frame")
}

func TestPrepareResolveFailureSurfacesReportWriteError(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter))

	gen := w.m.prepareGen
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(compatDoneMsg{
		gen:     gen,
		results: nil,
	})
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK:     false,
			Report: "Problem 1",
		},
	})
	w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})
	w.Send(reportWrittenMsg{
		err: errors.New("permission denied"),
	})

	content := w.view(t)
	assert.Contains(t, content, "Could not write the report: permission denied")
	assert.NotContains(t, content, "Full output:")
}

func TestPrepareSecurityBlockedOpensConfirmPrompt(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter))
	require.Equal(t, panelPrepare, w.m.panel)

	gen := w.m.prepareGen
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK:     false,
			Report: `found dompdf/dompdf[v3.1.4] but these were not loaded, because they are affected by security advisories ("PKSA-cv56-2228-pzqx")`,
		},
	})

	// The confirmation modal opens automatically.
	require.True(t, w.App.OverlayOpen())
	content := w.view(t)
	assert.Contains(t, content, "security advisories")
	assert.Contains(t, content, "Continue without security audit")
	assert.Contains(t, content, "Shopware 6 Security plugin")

	// Confirming disables audit blocking and restarts the preparation run.
	w.Send(specialKey(tea.KeyLeft)) // move from the safe default (Cancel) to Continue
	cmd := w.Send(specialKey(tea.KeyEnter))
	require.NotNil(t, cmd)
	w.Send(cmd()) // deliver the prompt result without running the prepare batch

	assert.False(t, w.App.OverlayOpen())
	assert.True(t, w.m.upgrader.AuditBlockDisabled())
	assert.Equal(t, gen+1, w.m.prepareGen, "confirming starts a fresh preparation run")
	assert.True(t, w.m.prepare.loading(), "the new run starts from scratch")
}

func TestPrepareSecurityBlockedCancelStaysBlocked(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter))

	gen := w.m.prepareGen
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK:     false,
			Report: "not loaded, because they are affected by security advisories",
		},
	})
	require.True(t, w.App.OverlayOpen())

	// Enter on the default (Cancel) dismisses without disabling the audit.
	cmd := w.Send(specialKey(tea.KeyEnter))
	require.NotNil(t, cmd)
	w.Send(cmd())

	assert.False(t, w.App.OverlayOpen())
	assert.False(t, w.m.upgrader.AuditBlockDisabled())
	assert.Equal(t, gen, w.m.prepareGen, "cancel keeps the current run")

	// Finish the remaining checks: the panel stays blocked with a tailored
	// status; rechecking (r) would reopen the prompt.
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(compatDoneMsg{
		gen:     gen,
		results: nil,
	})
	w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})
	assert.Contains(t, w.view(t), "Dependencies are blocked by security advisories")
}

func TestPrepareResolveFailureKeepsQueueForFlaggedExtensions(t *testing.T) {
	deprecated := okResult()
	deprecated.Status = backend.ExtDeprecated
	w := wizardAtPrepare(t, []backend.ExtensionResult{deprecated}, false)

	// Deprecated/review findings are only visible in the queue, so a failed
	// resolution must not replace it with the conflict summary.
	content := w.view(t)
	assert.Contains(t, content, "Extension queue")
	assert.Contains(t, content, "SwagDemo")
	assert.NotContains(t, content, "Composer conflict")
	assert.Contains(t, content, "1 extensions need attention")
}

func TestPreparePanelBlocked(t *testing.T) {
	// Flagged extensions AND a failed composer resolution: blocked.
	w := wizardAtPrepare(t, []backend.ExtensionResult{blockedResult(), okResult()}, false)

	content := w.view(t)
	assert.Contains(t, content, "BLOCKED")
	assert.Contains(t, content, "1 extensions need attention")
	assert.Contains(t, content, "AcmeERPConnector")
	assert.Contains(t, content, "3.2.0 -> none")

	w.Send(key('c'))
	assert.Equal(t, panelPrepare, w.m.panel, "an unresolvable upgrade cannot start")
}

func TestPreparePanelShowsResolvedVersions(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter))
	require.Equal(t, panelPrepare, w.m.panel)

	gen := w.m.prepareGen
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(compatDoneMsg{
		gen:     gen,
		results: []backend.ExtensionResult{okResult()},
	})
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK: true,
			Changes: []backend.PackageChange{
				{
					Name: "swag/demo",
					From: "2.0.0",
					To:   "2.1.3",
					Op:   "upgrade",
				},
			},
		},
	})
	w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})

	content := w.view(t)
	assert.Contains(t, content, "2.0.0 -> 2.1.3", "queue shows the version composer resolved to")
	assert.Contains(t, content, "needs update", "resolved upgrade must not stay labeled ok")
}

func TestPreparePanelBlocksExtensionDowngradeAndScopesReportExport(t *testing.T) {
	dir := t.TempDir()
	shell, m := newAppWithModel(t.Context(), Options{
		ProjectRoot: dir,
		EnvName:     "local",
	})
	h := &app.Harness{
		App: shell,
	}
	h.Send(tea.WindowSizeMsg{
		Width:  110,
		Height: 34,
	})
	w := &wizard{
		Harness: h,
		m:       m,
	}
	w.Send(specialKey(tea.KeyEnter))
	w.Send(checksDoneMsg{
		readiness: testReadiness(false),
	})
	w.Send(catalogLoadedMsg{
		catalog: testCatalog(),
	})
	w.Send(specialKey(tea.KeyEnter))
	require.Equal(t, panelPrepare, w.m.panel)

	gen := w.m.prepareGen
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(compatDoneMsg{
		gen: gen,
		results: []backend.ExtensionResult{
			{
				Extension: backend.InstalledExtension{
					Name:            "RedMagnalisterSW6",
					Package:         "store.shopware.com/redmagnalistersw6",
					Version:         "3.3.139",
					ComposerManaged: true,
				},
				Status:    backend.ExtOK,
				Available: "3.3.139",
			},
		},
	})
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK: true,
			Changes: []backend.PackageChange{
				{
					Name: "store.shopware.com/redmagnalistersw6",
					From: "3.3.139",
					To:   "3.3.100",
					Op:   "downgrade",
				},
			},
		},
	})
	staleExportCmd := w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})
	require.NotNil(t, staleExportCmd, "blocking downgrade schedules automatic report export")

	assert.False(t, w.m.prepare.ready(), "an extension downgrade must block continuing")
	content := w.view(t)
	assert.Contains(t, content, "BLOCKED")
	assert.Contains(t, content, "downgrade")
	assert.Contains(t, content, "3.3.139 -> 3.3.100")

	w.Send(key('c'))
	assert.Equal(t, panelPrepare, w.m.panel, "continue must not advance when an extension would be downgraded")

	// Starting a new preparation run invalidates the earlier report export:
	// running the stale command must not write report.md or emit a message.
	w.Send(key('r'))
	require.Equal(t, gen+1, w.m.prepareGen)
	assert.Nil(t, staleExportCmd(), "superseded preparation report export must be dropped")
	_, statErr := os.Stat(w.m.upgrader.ReportPath())
	assert.ErrorIs(t, statErr, os.ErrNotExist, "superseded export must not write report.md")
	w.Send(reportWrittenMsg{
		gen:  gen,
		path: "/stale/report.md",
	})
	assert.Empty(t, w.m.prepare.reportPath, "stale report completion message must be ignored")
}

func TestPreparePanelBlockerDisprovenByResolve(t *testing.T) {
	// Repository metadata flags an extension as blocked, but composer resolves
	// the upgrade with extensions passed as "*": the solver's verdict wins and
	// the stale blocker is downgraded to ok instead of scaring the user.
	w := wizardAtPrepare(t, []backend.ExtensionResult{blockedResult(), okResult()}, true)

	content := w.view(t)
	assert.Contains(t, content, "READY")
	assert.NotContains(t, content, "BLOCKED")

	w.Send(key('c'))
	assert.Equal(t, panelReview, w.m.panel)
}

func TestPreparePanelFlaggedButResolvable(t *testing.T) {
	// A non-blocking flag (manual review) survives a successful resolve — the
	// user should still look at it, it just does not block.
	review := blockedResult()
	review.Status = backend.ExtReview
	review.Detail = "Local extension — review it manually."
	w := wizardAtPrepare(t, []backend.ExtensionResult{review, okResult()}, true)

	content := w.view(t)
	assert.Contains(t, content, "REVIEW")
	assert.Contains(t, content, "Composer resolved the upgrade")
	assert.NotContains(t, content, "BLOCKED")

	w.Send(key('c'))
	assert.Equal(t, panelReview, w.m.panel, "flagged extensions alone do not block")
}

func TestPreparePanelComposerBlocked(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, false)

	content := w.view(t)
	assert.Contains(t, content, "BLOCKED")
	assert.Contains(t, content, "Composer cannot resolve this upgrade")

	w.Send(key('c'))
	assert.Equal(t, panelPrepare, w.m.panel)
}

func TestExtensionDetailPathInstalledBlocked(t *testing.T) {
	result := backend.ExtensionResult{
		Extension: backend.InstalledExtension{
			Name:            "MyCustomPlugin",
			Package:         "acme/custom-plugin",
			Version:         "1.0.0",
			ComposerManaged: true,
			PathInstalled:   true,
			Path:            "custom/static-plugins/MyCustomPlugin",
		},
		Status: backend.ExtBlocked,
		Detail: "The installed package requires shopware/core ~6.6.0, which does not allow Shopware 6.7.11.0.",
	}
	detail := newExtensionDetail(result, "Target 6.7.11.0", false)
	content := ansi.Strip(detail.View(110, 34))
	assert.Contains(t, content, "Blocked local extension")
	assert.Contains(t, content, "Update the plugin's shopware/core constraint")
	assert.Contains(t, content, "custom/static-plugins/MyCustomPlug")
	assert.NotContains(t, content, "Ask the vendor for a compatible release")
}

func TestExtensionDetailOverlay(t *testing.T) {
	// A failed resolve keeps the metadata blocker (a successful one would
	// disprove and downgrade it).
	w := wizardAtPrepare(t, []backend.ExtensionResult{blockedResult(), okResult()}, false)

	w.Send(specialKey(tea.KeyEnter))
	require.True(t, w.App.OverlayOpen())
	content := w.view(t)
	assert.Contains(t, content, "Blocked extension")
	assert.Contains(t, content, "AcmeERPConnector")
	assert.Contains(t, content, "Ask the vendor for a compatible release")

	cmd := w.Send(specialKey(tea.KeyEscape))
	require.NotNil(t, cmd)
	w.SendCmd(cmd)
	assert.False(t, w.App.OverlayOpen())
}

func TestExtensionDetailVariants(t *testing.T) {
	cases := []struct {
		status backend.ExtStatus
		badge  string
	}{
		{backend.ExtOK, "OK"},
		{backend.ExtNeedsUpdate, "NEEDS UPDATE"},
		{backend.ExtDowngrade, "DOWNGRADE BLOCKED"},
		{backend.ExtMismatch, "NEEDS REVIEW"},
		{backend.ExtDeprecated, "REPLACE REQUIRED"},
		{backend.ExtBlocked, "BLOCKED"},
		{backend.ExtReview, "REVIEW"},
	}

	for _, tc := range cases {
		result := okResult()
		result.Status = tc.status
		detail := newExtensionDetail(result, "Target 6.7.11.0", true)
		content := ansi.Strip(detail.View(110, 34))
		assert.Contains(t, content, tc.badge, "status %v renders its badge", tc.status)
		assert.Contains(t, content, "User action")
	}

	// Before Composer finishes resolving, ExtNeedsUpdate shows provisional
	// minimum wording; once resolved, it shows the exact selected version.
	update := okResult()
	update.Status = backend.ExtNeedsUpdate
	update.Available = "2.1.0"
	provisional := newExtensionDetail(update, "Target 6.7.11.0", false)
	provisionalView := ansi.Strip(provisional.View(110, 34))
	assert.Contains(t, provisionalView, "2.1.0 or higher")
	assert.Contains(t, provisionalView, "updates it to 2.1.0+")

	resolved := newExtensionDetail(update, "Target 6.7.11.0", true)
	resolvedView := ansi.Strip(resolved.View(110, 34))
	assert.Contains(t, resolvedView, "Target")
	assert.NotContains(t, resolvedView, "2.1.0 or higher")
	assert.NotContains(t, resolvedView, "2.1.0+")
}

func TestExtensionDetailPrefersStoreListingLink(t *testing.T) {
	result := okResult()
	result.ChangelogURL = "https://store.shopware.com/swag-demo.html"
	store := newExtensionDetail(result, "Target 6.7.11.0", true)
	content := ansi.Strip(store.View(110, 34))
	assert.Contains(t, content, "View in Store")
	assert.Contains(t, content, "Open the Shopware Store listing")
	assert.NotContains(t, content, "View changelog")

	result.ChangelogURL = "https://packagist.org/packages/swag/demo"
	packagist := newExtensionDetail(result, "Target 6.7.11.0", true)
	content = ansi.Strip(packagist.View(110, 34))
	assert.Contains(t, content, "View changelog")
	assert.Contains(t, content, "Open release notes in browser")
	assert.NotContains(t, content, "View in Store")
}

func TestPreparePanelBlocksRemovedExtension(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter))
	require.Equal(t, panelPrepare, w.m.panel)

	gen := w.m.prepareGen
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(compatDoneMsg{
		gen:     gen,
		results: []backend.ExtensionResult{okResult()},
	})
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK: true,
			Changes: []backend.PackageChange{{
				Name: "swag/demo",
				From: "2.0.0",
				Op:   "remove",
			}},
		},
	})
	w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})

	assert.False(t, w.m.prepare.ready())
	content := w.view(t)
	assert.Contains(t, content, "BLOCKED")
	assert.Contains(t, content, "removed or incompatible")
}

func TestReviewPanelShowsAutomaticUpdatesAndPreservesExecutionPlan(t *testing.T) {
	w := wizardAtCheck(t, false)
	w.Send(specialKey(tea.KeyEnter))

	gen := w.m.prepareGen
	w.Send(envStatusMsg{
		gen:     gen,
		running: true,
	})
	w.Send(packagistMsg{
		gen:       gen,
		reachable: true,
	})
	w.Send(compatDoneMsg{
		gen:     gen,
		results: []backend.ExtensionResult{okResult()},
	})
	w.Send(resolveDoneMsg{
		gen: gen,
		result: backend.ResolveResult{
			OK: true,
			Changes: []backend.PackageChange{{
				Name: "swag/demo",
				From: "2.0.0",
				To:   "2.1.3",
				Op:   "upgrade",
			}},
		},
	})
	w.Send(phpInfoMsg{
		gen:         gen,
		requirement: ">=8.2",
		installed:   "8.3.1",
	})

	w.Send(key('c'))
	require.Equal(t, panelReview, w.m.panel)

	content := w.view(t)
	assert.Contains(t, content, "1 extensions to update")
	assert.Contains(t, content, "automatic")
	assert.Contains(t, content, "0 extensions to review")

	w.m.upgrader.DisableAuditBlock()
	data := w.m.reportData()
	assert.Contains(t, data.PlannedChanges, "run Composer with security blocking disabled (COMPOSER_NO_SECURITY_BLOCKING=1)")
	assert.Contains(t, data.PlannedChanges, "composer update --with-all-dependencies")
}

func TestReviewPanel(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	w.Send(key('c'))
	require.Equal(t, panelReview, w.m.panel)

	content := w.view(t)
	assert.Contains(t, content, "Review upgrade plan and start")
	assert.Contains(t, content, "composer update --with-all-dependencies")
	assert.Contains(t, content, "write .shopware-cli/upgrade/report.md")
	assert.Contains(t, content, "1 compatible extensions")
	assert.Contains(t, content, "Start upgrade")
	assert.Contains(t, content, "Export report")

	data := w.m.reportData()
	assert.Equal(t, "acme-shop", data.ProjectName)
	assert.Equal(t, "6.6.10.3", data.Current)
	assert.Equal(t, "6.7.11.0", data.Target)
	assert.Equal(t, ">=8.2", data.PHPRequirement)
	assert.Empty(t, data.ComposerReport, "no composer report when resolution succeeded")
}

func TestPrepareLoadsChangelogsIntoReport(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	assert.True(t, w.m.prepare.changelogsRequested,
		"changelog fetch starts once compatibility and resolution finished")

	changelogs := []backend.ExtensionChangelog{{
		Extension: "SwagDemo",
		From:      "2.0.0",
		To:        "2.1.0",
		StoreLink: "https://store.shopware.com/swag-demo.html",
		Entries: []backend.ChangelogEntry{{
			Version: "2.1.0",
			Date:    "2026-03-01",
			Text:    "Fixes",
		}},
	}}
	w.Send(changelogsMsg{
		gen:        w.m.prepareGen,
		changelogs: changelogs,
	})

	assert.Equal(t, changelogs, w.m.reportData().Changelogs)
	assert.Equal(t, "https://store.shopware.com/swag-demo.html", w.m.prepare.results[0].ChangelogURL)
}

func TestPrepareDropsStaleChangelogs(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	w.Send(changelogsMsg{
		gen: w.m.prepareGen - 1,
		changelogs: []backend.ExtensionChangelog{{
			Extension: "Old",
		}},
	})
	assert.Empty(t, w.m.reportData().Changelogs)
}

func TestReviewBackReturnsToPrepare(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	w.Send(key('c'))

	w.Send(specialKey(tea.KeyEscape))
	assert.Equal(t, panelPrepare, w.m.panel)
}

func TestRunPanelProgress(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	w.Send(key('c'))

	// Enter the run panel without starting a real runner.
	w.m.panel = panelRun
	w.m.run = runState{
		stepStates: make(map[backend.StepID]backend.CheckState),
		stepErrs:   make(map[backend.StepID]error),
	}

	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepComposerUpdate,
		State: backend.StateRunning,
	}))
	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepComposerUpdate,
		State: backend.StateRunning,
		Line:  "Updating dependencies",
	}))

	content := w.view(t)
	assert.Contains(t, content, "Upgrade in progress")
	assert.Contains(t, content, "RUNNING")
	assert.Contains(t, content, "composer update --with-all-dependencies")
	assert.Contains(t, content, "Updating dependencies")

	// Full-width log toggle.
	w.Send(key('l'))
	assert.True(t, w.m.run.fullLog)
	assert.Contains(t, w.view(t), "Updating dependencies")

	// Ctrl+c cancels instead of quitting while the run is unfinished.
	cmd := w.Send(ctrlC())
	assert.Nil(t, cmd, "quit is swallowed while the upgrade runs")

	// Successful finish moves to the done panel once the stream closes.
	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepFinished,
		State: backend.StateOK,
	}))
	w.Send(runClosedMsg{})
	assert.Equal(t, panelDone, w.m.panel)
	assert.True(t, w.m.done.succeeded)
}

func TestDonePanelSuccess(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	w.m.panel = panelDone
	w.m.done = doneState{
		succeeded: true,
	}

	content := w.view(t)
	assert.Contains(t, content, "Upgrade report")
	assert.Contains(t, content, "DONE")
	assert.Contains(t, content, "Shopware packages updated")
	assert.Contains(t, content, "6.6.10.3 -> 6.7.11.0")
	assert.Contains(t, content, "Commit composer.json and composer.lock")
	assert.Contains(t, content, "Shopware 6.7.11.0", "header shows the new version")

	cmd := w.Send(specialKey(tea.KeyEnter))
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd())
}

func TestDonePanelFailure(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	w.m.panel = panelDone
	w.m.done = doneState{
		succeeded: false,
		err:       assert.AnError,
	}

	content := w.view(t)
	assert.Contains(t, content, "Upgrade failed")
	assert.Contains(t, content, "FAILED")
	assert.Contains(t, content, "composer.json and composer.lock were restored")
	assert.Contains(t, content, "Run composer install to restore vendor/")
}

func TestEveryPanelFitsTheWindow(t *testing.T) {
	w := wizardAtPrepare(t, []backend.ExtensionResult{blockedResult(), okResult()}, true)

	panels := []panel{panelIntro, panelCheck, panelPrepare, panelReview, panelRun, panelDone}
	w.m.run.stepStates = make(map[backend.StepID]backend.CheckState)
	w.m.run.stepErrs = make(map[backend.StepID]error)

	for _, p := range panels {
		w.m.panel = p
		lines := strings.Split(w.View(), "\n")
		assert.Len(t, lines, 34, "panel %d fills the window height exactly", p)
	}
}

// captureUpgradeEvents replaces the tracking seam and returns the recorded tags.
func captureUpgradeEvents(t *testing.T) *[]map[string]string {
	t.Helper()
	original := trackEvent
	t.Cleanup(func() { trackEvent = original })

	events := &[]map[string]string{}
	trackEvent = func(_ context.Context, event string, tags map[string]string) {
		assert.Equal(t, tracking.EventProjectUpgrade, event)
		*events = append(*events, tags)
	}
	return events
}

// wizardAtRun puts the wizard on the progress panel with the first step done.
func wizardAtRun(t *testing.T) *wizard {
	t.Helper()
	w := wizardAtPrepare(t, []backend.ExtensionResult{okResult()}, true)
	w.Send(key('c'))
	w.m.panel = panelRun
	w.m.run = runState{
		stepStates: make(map[backend.StepID]backend.CheckState),
		stepErrs:   make(map[backend.StepID]error),
	}
	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepRewriteComposer,
		State: backend.StateOK,
	}))
	return w
}

func TestRunPanelFailureReportsTheFailingStep(t *testing.T) {
	events := captureUpgradeEvents(t)
	w := wizardAtRun(t)

	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepComposerUpdate,
		State: backend.StateFail,
		Err:   errors.New("boom"),
	}))
	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepFinished,
		State: backend.StateFail,
		Err:   errors.New("boom"),
	}))
	cmd := w.Send(runClosedMsg{})

	assert.Equal(t, panelDone, w.m.panel)
	assert.False(t, w.m.done.succeeded)
	require.NotNil(t, cmd)
	cmd()

	require.Len(t, *events, 1)
	assert.Equal(t, tracking.ResultFailure, (*events)[0][tracking.TagResult])
	assert.Equal(t, "composer_update", (*events)[0][tracking.TagFailedStep])
	assert.Equal(t, "6.7.11.0", (*events)[0][tracking.TagTargetVersion])
	assert.Equal(t, "true", (*events)[0][tracking.TagInteractive])
}

func TestRunPanelCtrlCReportsCancelled(t *testing.T) {
	events := captureUpgradeEvents(t)
	w := wizardAtRun(t)
	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepComposerUpdate,
		State: backend.StateRunning,
	}))

	// ctrl+c during the run cancels the runner instead of quitting.
	w.Send(ctrlC())
	assert.Equal(t, panelRun, w.m.panel)

	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepComposerUpdate,
		State: backend.StateFail,
		Err:   context.Canceled,
	}))
	w.Send(runEventMsg(backend.StepEvent{
		Step:  backend.StepFinished,
		State: backend.StateFail,
		Err:   context.Canceled,
	}))
	cmd := w.Send(runClosedMsg{})

	assert.Equal(t, panelDone, w.m.panel)
	require.NotNil(t, cmd)
	cmd()

	require.Len(t, *events, 1)
	assert.Equal(t, tracking.ResultCancelled, (*events)[0][tracking.TagResult])
	assert.Equal(t, "composer_update", (*events)[0][tracking.TagFailedStep])
}
