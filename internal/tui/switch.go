package tui

import (
	"charm.land/lipgloss/v2"
)

// SwitchOptions configure a Switch.
type SwitchOptions struct {
	// Label is rendered in front of the track.
	Label string
	// On puts the knob on the right.
	On bool
	// Focused highlights the switch in the brand color.
	Focused bool
}

// Switch is a two-position slider with its label and state: knob left is
// off, knob right is on, e.g. "Show password  ──●  On".
type Switch struct {
	opts SwitchOptions
}

// NewSwitch creates a switch.
func NewSwitch(opts SwitchOptions) Switch {
	return Switch{
		opts: opts,
	}
}

// Render implements the component contract.
func (s Switch) Render() string {
	track, state := "●──", "Off"
	if s.opts.On {
		track, state = "──●", "On"
	}
	style := lipgloss.NewStyle().Foreground(MutedColor)
	if s.opts.Focused {
		style = lipgloss.NewStyle().Foreground(BrandColor).Bold(true)
	}
	return style.Render(s.opts.Label + "  " + track + "  " + state)
}
