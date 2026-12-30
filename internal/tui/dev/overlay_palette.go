package dev

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/internal/tui/app"
)

type paletteCommand struct {
	Label    string
	Shortcut string
	ID       string
}

// paletteState carries the current watcher states so the palette can show only
// the relevant Start/Stop entry per watcher instead of both.
type paletteState struct {
	adminWatchActive bool
	sfWatchActive    bool
}

// buildPaletteCommands returns the command list, collapsing each watcher's
// Start/Stop pair into whichever action applies for its current state.
func buildPaletteCommands(state paletteState) []paletteCommand {
	cmds := []paletteCommand{
		{
			Label: "Open Storefront",
			ID:    "open-shop",
		},
		{
			Label: "Open Admin",
			ID:    "open-admin",
		},
		{
			Label: "Clear Cache",
			ID:    "cache-clear",
		},
		{
			Label: "Build Administration",
			ID:    "admin-build",
		},
		{
			Label: "Build Storefront",
			ID:    "sf-build",
		},
	}

	if state.adminWatchActive {
		cmds = append(cmds, paletteCommand{
			Label: "Stop Admin Watcher",
			ID:    "admin-watch-stop",
		})
	} else {
		cmds = append(cmds, paletteCommand{
			Label: "Start Admin Watcher",
			ID:    "admin-watch-start",
		})
	}

	if state.sfWatchActive {
		cmds = append(cmds, paletteCommand{
			Label: "Stop Storefront Watcher",
			ID:    "sf-watch-stop",
		})
	} else {
		cmds = append(cmds, paletteCommand{
			Label: "Start Storefront Watcher",
			ID:    "sf-watch-start",
		})
	}

	cmds = append(cmds, paletteCommand{
		Label: "Quit",
		ID:    "quit",
	})
	return cmds
}

type paletteResultMsg struct{ ID string }

type commandPalette struct {
	filter   textinput.Model
	cursor   int
	filtered []int
	commands []paletteCommand
}

func newCommandPalette(state paletteState) *commandPalette {
	ti := textinput.New()
	ti.Prompt = lipgloss.NewStyle().Foreground(tui.BrandColor).Render("> ")
	ti.Placeholder = "Type to filter"
	ti.CharLimit = 64
	ti.Focus()

	cp := &commandPalette{
		filter:   ti,
		commands: buildPaletteCommands(state),
	}
	cp.applyFilter()
	return cp
}

func (cp *commandPalette) Init() tea.Cmd { return textinput.Blink }

func (cp *commandPalette) ID() string { return "palette" }

func (cp *commandPalette) applyFilter() {
	query := strings.ToLower(cp.filter.Value())
	cp.filtered = nil
	for i, cmd := range cp.commands {
		if query == "" || strings.Contains(strings.ToLower(cmd.Label), query) {
			cp.filtered = append(cp.filtered, i)
		}
	}
	if cp.cursor >= len(cp.filtered) {
		cp.cursor = max(len(cp.filtered)-1, 0)
	}
}

func (cp *commandPalette) selectedID() string {
	if len(cp.filtered) == 0 {
		return ""
	}
	return cp.commands[cp.filtered[cp.cursor]].ID
}

func (cp *commandPalette) Update(msg tea.Msg) (app.Overlay, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		// Forward non-key input (e.g. tea.PasteMsg) to the filter input.
		var cmd tea.Cmd
		cp.filter, cmd = cp.filter.Update(msg)
		cp.applyFilter()
		return cp, cmd
	}

	switch key.String() {
	case "esc", "ctrl+p":
		return nil, app.Emit(paletteResultMsg{})
	case tui.KeyUp:
		if cp.cursor > 0 {
			cp.cursor--
		}
		return cp, nil
	case tui.KeyDown:
		if cp.cursor < len(cp.filtered)-1 {
			cp.cursor++
		}
		return cp, nil
	case tui.KeyEnter:
		return nil, app.Emit(paletteResultMsg{
			ID: cp.selectedID(),
		})
	}

	var cmd tea.Cmd
	cp.filter, cmd = cp.filter.Update(msg)
	cp.applyFilter()
	return cp, cmd
}

func (cp *commandPalette) View(width, height int) string {
	paletteWidth := min(width-4, 70)
	innerWidth := paletteWidth - 6

	titleStyle := lipgloss.NewStyle().Bold(true).Foreground(tui.BrandColor)

	var b strings.Builder
	b.WriteString(titleStyle.Render("Commands"))
	b.WriteString("\n\n")
	b.WriteString(cp.filter.View())
	b.WriteString("\n\n")

	selectedStyle := lipgloss.NewStyle().
		Foreground(tui.BrandColor).
		Background(tui.SelectedBgColor).
		Bold(true).
		Width(innerWidth)
	normalStyle := lipgloss.NewStyle().
		Foreground(tui.TextColor).
		Width(innerWidth)
	shortcutStyle := lipgloss.NewStyle().Foreground(tui.MutedColor)
	selectedShortcutStyle := lipgloss.NewStyle().
		Foreground(tui.MutedColor).
		Background(tui.SelectedBgColor)

	for i, idx := range cp.filtered {
		cmd := cp.commands[idx]
		rowStyle, scStyle := normalStyle, shortcutStyle
		if i == cp.cursor {
			rowStyle, scStyle = selectedStyle, selectedShortcutStyle
		}
		if cmd.Shortcut != "" {
			sc := scStyle.Render(cmd.Shortcut)
			gap := max(innerWidth-lipgloss.Width(cmd.Label)-lipgloss.Width(cmd.Shortcut), 1)
			b.WriteString(rowStyle.Render(cmd.Label + strings.Repeat(" ", gap) + sc))
		} else {
			b.WriteString(rowStyle.Render(cmd.Label))
		}
		b.WriteString("\n")
	}
	if len(cp.filtered) == 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(tui.MutedColor).Render("No matching commands"))
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(tui.ShortcutBar(
		tui.Shortcut{
			Key:   "↑/↓",
			Label: "Choose",
		},
		tui.Shortcut{
			Key:   "enter",
			Label: "Confirm",
		},
		tui.Shortcut{
			Key:   "esc",
			Label: "Cancel",
		},
	))

	return centeredModal(b.String(), paletteWidth, width, height)
}

func centeredModal(content string, modalWidth, width, height int) string {
	return tui.NewModal(tui.ModalOptions{
		MaxWidth:   modalWidth,
		AreaWidth:  width,
		AreaHeight: height,
	}).Render(content)
}
