package dev

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/shopware/shopware-cli/internal/shop/install"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/internal/tui/app"
)

// windowTitle names the terminal window per phase, e.g. "[project] · Overview".
func (m Model) windowTitle() string {
	dir := "[" + filepath.Base(m.projectRoot) + "] · "

	switch m.phase {
	case phaseDashboard:
		return dir + tabNames[m.activeTab]
	case phaseStarting:
		return dir + "Starting..."
	case phaseStopping:
		return dir + "Stopping"
	case phaseInstallPrompt:
		return dir + "Install"
	case phaseInstalling:
		return dir + "Installing..."
	case phaseInstallFailed:
		return dir + "Installation failed"
	case phaseTask:
		return ""
	case phaseMigrationWizard:
		return dir + "Setup"
	case phasePortConflict:
		return dir + "Port conflict"
	}
	return dir + "shopware-cli"
}

// chromeHeader renders the shell header: the tab strip on the dashboard, the
// branding line everywhere else.
func (m Model) chromeHeader(ctx app.Context) string {
	if m.phase == phaseDashboard {
		return buildTabHeader(m.header, int(m.activeTab), ctx.Width)
	}
	return m.header.View(ctx.Width)
}

// chromeFooter renders the shell footer: tab-specific shortcuts on the
// dashboard, the phase footer with its per-phase hint everywhere else.
func (m Model) chromeFooter(ctx app.Context) string {
	if m.phase == phaseDashboard {
		return m.renderDashboardFooter(ctx.Width)
	}
	return tui.PhaseFooter(m.phaseFooterHint(), "Exit")
}

func (m Model) phaseFooterHint() string {
	switch m.phase {
	case phaseStarting, phaseStopping, phaseInstalling:
		return tui.ShortcutBadge("l", "Toggle logs")
	case phaseInstallFailed:
		return tui.ShortcutBadge("←/→", "Choose") + "  " +
			tui.ShortcutBadge("enter", "Confirm") + "  " +
			tui.ShortcutBadge("l", "Toggle logs")
	case phaseInstallPrompt:
		return m.installFooterHint()
	case phaseMigrationWizard:
		return m.migrationWizard.footerHint()
	case phaseDashboard, phaseTask, phasePortConflict:
		return ""
	}
	return ""
}

// View renders the main region (the content box between the shell's header
// and footer chrome).
func (m Model) View(ctx app.Context) string {
	if ctx.Width == 0 || ctx.Height == 0 {
		return ""
	}

	switch m.phase {
	case phaseDashboard:
		return m.renderDashboard(ctx)
	case phaseStarting, phaseStopping, phaseInstallPrompt, phaseInstalling, phaseInstallFailed, phasePortConflict:
		return m.renderPhase(ctx)
	case phaseTask:
		return m.renderTask(ctx)
	case phaseMigrationWizard:
		wizard := m.migrationWizard
		wizard.cardWidth, wizard.cardHeight = phaseCardBounds(ctx)
		return renderPhaseBox(wizard.viewContent(), ctx.Width, ctx.MainHeight)
	}
	return ""
}

// phaseCardBounds returns the room a phase card has inside renderPhaseBox (border plus 1x3 padding).
func phaseCardBounds(ctx app.Context) (int, int) {
	return ctx.Width - 8, ctx.MainHeight - 4
}

func (m Model) renderDashboard(ctx app.Context) string {
	boxHeight := ctx.MainHeight

	padV := 1
	padH := 3
	if m.activeTab == tabInstance {
		padV = 0
		padH = 1
	}

	contentH := boxHeight - padV*2 - 1
	contentW := ctx.Width - padH*2 - 2

	var content string
	switch m.activeTab {
	case tabOverview:
		content = m.overview.View(ctx.Width, contentH)
	case tabInstance:
		m.instance.SetSize(contentW, contentH)
		content = m.instance.View()
	case tabConfig:
		content = m.configTab.View(ctx.Width, boxHeight)
	}

	contentBox := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderTop(false).
		BorderForeground(tui.BorderColor).
		Padding(padV, padH).
		Width(ctx.Width).
		Height(boxHeight)

	return contentBox.Render(content)
}

func (m Model) renderDashboardFooter(width int) string {
	mouse := tui.Shortcut{
		Key:   "drag",
		Label: "Copy text",
	}

	switch m.activeTab {
	case tabInstance:
		return tui.ShortcutBarFit(width,
			tui.Shortcut{
				Key:   "↑/↓",
				Label: "Navigate",
			},
			tui.Shortcut{
				Key:   "enter",
				Label: "Select source",
			},
			tui.Shortcut{
				Key:   "pgup/pgdn",
				Label: "Scroll logs",
			},
			mouse,
			tui.Shortcut{
				Key:   "tab",
				Label: "Next tab",
			},
			tui.Shortcut{
				Key:   "ctrl+c",
				Label: "Exit",
			},
		)
	case tabConfig:
		return tui.ShortcutBarFit(width,
			tui.Shortcut{
				Key:   "↑/↓",
				Label: "Navigate",
			},
			tui.Shortcut{
				Key:   "enter",
				Label: "Edit/Save",
			},
			tui.Shortcut{
				Key:   "tab",
				Label: "Next tab",
			},
			tui.Shortcut{
				Key:   "ctrl+c",
				Label: "Exit",
			},
		)
	case tabOverview:
		return tui.ShortcutBarFit(width,
			tui.Shortcut{
				Key:   "↑/↓",
				Label: "Focus item",
			},
			tui.Shortcut{
				Key:   "enter",
				Label: "Activate",
			},
			tui.Shortcut{
				Key:   "ctrl+p",
				Label: "Commands",
			},
			mouse,
			tui.Shortcut{
				Key:   "tab",
				Label: "Next tab",
			},
			tui.Shortcut{
				Key:   "ctrl+c",
				Label: "Exit",
			},
		)
	}

	return tui.ShortcutBarFit(width,
		tui.Shortcut{
			Key:   "ctrl+p",
			Label: "Commands",
		},
		tui.Shortcut{
			Key:   "tab",
			Label: "Next tab",
		},
		tui.Shortcut{
			Key:   "ctrl+c",
			Label: "Exit",
		},
	)
}

func (m Model) renderPhase(ctx app.Context) string {
	var content strings.Builder
	cardWidth, cardHeight := phaseCardBounds(ctx)

	switch m.phase {
	case phaseStarting:
		if m.dockerShowLogs {
			return m.renderDockerLogs("Starting Docker containers...", ctx.Width, ctx.MainHeight)
		}
		cardContent := m.dockerSpinner.View() + " Starting Docker containers..."
		content.WriteString(tui.RenderPhaseCardFit(cardContent, cardWidth, cardHeight))
	case phaseStopping:
		if m.dockerShowLogs {
			return m.renderDockerLogs("Stopping Docker containers...", ctx.Width, ctx.MainHeight)
		}
		cardContent := m.dockerSpinner.View() + " Stopping Docker containers..."
		content.WriteString(tui.RenderPhaseCardFit(cardContent, cardWidth, cardHeight))
	case phaseInstallPrompt:
		var card strings.Builder
		m.renderInstallPrompt(&card, tui.PhaseCardContentRows(cardHeight))
		content.WriteString(tui.RenderPhaseCardFit(card.String(), cardWidth, cardHeight))
	case phaseInstalling:
		if m.installProg.showLogs {
			return m.renderDockerLogs("Installing Shopware...", ctx.Width, ctx.MainHeight)
		}
		var card strings.Builder
		total := len(install.Steps)
		pctText := fmt.Sprintf(" %d%%", int(float64(m.installProg.currentStep)/float64(total)*100))
		card.WriteString(m.installProg.progress.View())
		card.WriteString(tui.DimStyle.Render(pctText))
		card.WriteString("\n\n")

		items := make([]tui.StepItem, len(install.Steps))
		for i, sp := range install.Steps {
			switch {
			case i < m.installProg.currentStep || (i == m.installProg.currentStep && m.installProg.done):
				items[i] = tui.StepItem{
					Label: sp.Label,
					State: tui.StepStateDone,
				}
			case i == m.installProg.currentStep && !m.installProg.done:
				items[i] = tui.StepItem{
					Label:     sp.Label,
					State:     tui.StepStateActive,
					Indicator: m.installProg.spinner.View(),
				}
			default:
				items[i] = tui.StepItem{
					Label: tui.DimStyle.Render(sp.Label),
					State: tui.StepStatePending,
				}
			}
		}
		card.WriteString(tui.NewStepList(tui.StepListOptions{
			Steps: items,
		}).Render())
		body := strings.TrimRight(card.String(), "\n")
		rendered := tui.RenderPhaseCardFit(body, cardWidth, cardHeight)
		if m.installProg.resume {
			// The notice gives way on small terminals rather than cropping the steps.
			withNotice := tui.RenderPhaseCardFit(tui.DimStyle.Render(install.ResumeNotice)+"\n\n"+body, cardWidth, cardHeight)
			if lipgloss.Height(withNotice) <= cardHeight {
				rendered = withNotice
			}
		}
		content.WriteString(rendered)
	case phaseInstallFailed:
		if m.installProg.showLogs {
			// Appended at render time, not when the install failed: output is
			// still draining from the stream buffer at that point, so a stored
			// notice would end up somewhere in the middle of the log.
			lines := append(slices.Clone(m.overlayLines), m.installFailureNotice()...)
			return m.renderLogScreen("Installation failed", lines, ctx.Width, ctx.MainHeight)
		}
		content.WriteString(tui.RenderPhaseCardFit(m.renderInstallFailed(), cardWidth, cardHeight))
	case phasePortConflict:
		var card strings.Builder
		card.WriteString(errorStyle.Render("Ports already in use"))
		card.WriteString("\n\n")
		card.WriteString(portConflictLines(m.portConflicts))
		card.WriteString("\n")
		card.WriteString(helpStyle.Render("Press q to exit"))
		content.WriteString(tui.RenderPhaseCardFit(strings.TrimRight(card.String(), "\n"), cardWidth, cardHeight))
	case phaseDashboard, phaseTask, phaseMigrationWizard:
		// Rendered by the outer View() dispatch, not here.
	}

	return renderPhaseBox(content.String(), ctx.Width, ctx.MainHeight)
}

// installFailureSummary is the headline and subtitle shared by the failure
// card and the notice closing the log view. The helper's raw error stays in
// the logs.
func installFailureSummary() string {
	var b strings.Builder
	b.WriteString(headlineErrorStyle.Render("Installation failed"))
	b.WriteString("\n")
	b.WriteString(tui.DimStyle.Render("The installation process failed because an error occurred."))

	return b.String()
}

// renderInstallFailureActions renders the recovery choices below the summary.
func (m Model) renderInstallFailureActions() string {
	labels := make([]string, len(installFailureActions))
	for i, action := range installFailureActions {
		labels[i] = installFailureActionLabels[action]
	}
	return tui.NewButtonRow(tui.ButtonRowOptions{
		Labels: labels,
		Active: installFailureActionIndex(m.installProg.action),
	}).Render()
}

// renderInstallFailed renders the failed-install card: headline, subtitle,
// how to open the logs, and the recovery choices.
func (m Model) renderInstallFailed() string {
	var b strings.Builder
	b.WriteString(installFailureSummary())
	b.WriteString("\n\n")
	b.WriteString(valueStyle.Render("Toggle the logs with "))
	b.WriteString(keyCapStyle.Render("l"))
	b.WriteString(valueStyle.Render(" to inspect details."))
	b.WriteString("\n\n")
	b.WriteString(m.renderInstallFailureActions())

	return b.String()
}

// installFailureNotice returns the failure summary and recovery choices as
// boxed log lines. They are returned per line so the log screen's tail
// calculation stays accurate.
func (m Model) installFailureNotice() []string {
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(tui.ErrorColor).
		Padding(1, 2).
		Render(installFailureSummary() + "\n\n" + m.renderInstallFailureActions())

	return append([]string{""}, strings.Split(box, "\n")...)
}

// renderPhaseBox renders content centered inside the rounded main-region box.
func renderPhaseBox(content string, width, boxHeight int) string {
	contentBox := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(tui.BorderColor).
		Padding(1, 3).
		Width(width).
		Height(boxHeight).
		AlignVertical(lipgloss.Center).
		AlignHorizontal(lipgloss.Center)

	contentWidth := lipgloss.Width(content)
	normalized := lipgloss.NewStyle().Width(contentWidth).Render(content)

	return contentBox.Render(normalized)
}

// renderTask renders the phaseTask log screen: the task's streamed output
// plus a dismissal hint once it finished.
func (m Model) renderTask(ctx app.Context) string {
	lines := m.task.Lines()
	if m.task.Done() {
		hint := helpStyle.Render("Done. Press any key to close.")
		if err := m.task.Err(); err != nil {
			hint = errorStyle.Render("Failed: " + err.Error())
		}
		lines = append(slices.Clone(lines), "", hint)
	}
	return m.renderLogScreen(m.task.StatusTitle(), lines, ctx.Width, ctx.MainHeight)
}

func (m Model) renderDockerLogs(title string, width, boxHeight int) string {
	return m.renderLogScreen(title, m.overlayLines, width, boxHeight)
}

func (m Model) renderLogScreen(title string, lines []string, width, boxHeight int) string {
	visibleRows := boxHeight - 6
	if visibleRows < 1 {
		visibleRows = 1
	}
	// Border (2) plus the horizontal padding below (3 each side).
	contentWidth := width - 8

	var body strings.Builder
	body.WriteString(panelHeaderStyle.Render(title))
	body.WriteString("\n\n")

	for _, line := range tui.TailWrappedLines(lines, visibleRows, contentWidth) {
		body.WriteString(line)
		body.WriteString("\n")
	}
	if len(lines) == 0 {
		body.WriteString(helpStyle.Render("Waiting for command output..."))
	}

	contentBox := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(tui.BorderColor).
		Padding(1, 3).
		Width(width).
		Height(boxHeight)

	return contentBox.Render(body.String())
}

func (m Model) overlayMaxLines() int {
	if m.height <= 0 {
		return 10
	}
	const overhead = 6
	maxLines := m.height - 2 - overhead
	if maxLines < 10 {
		return 10
	}
	return maxLines
}
