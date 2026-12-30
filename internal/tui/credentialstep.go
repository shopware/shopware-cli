package tui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// CredFocus identifies which element of a credential step (username field,
// password field, or the show-password switch) currently has focus.
type CredFocus int

const (
	CredFocusUsername CredFocus = iota
	CredFocusPassword
	CredFocusShowPassword
)

// CredentialStepOptions configure NewCredentialStep.
type CredentialStepOptions struct {
	// Username and Password pre-fill the inputs.
	Username string
	Password string
	// Placeholders shown when the inputs are empty.
	UsernamePlaceholder string
	PasswordPlaceholder string
	// Prompts rendered in front of the inputs (default none).
	UsernamePrompt string
	PasswordPrompt string
	// Labels rendered above the inputs and the optional hint beside the
	// password label.
	UsernameLabel string
	PasswordLabel string
	PasswordHint  string
	// CharLimit bounds both inputs (default 64).
	CharLimit int
	// ValidatePassword rejects a password on submit; nil accepts anything.
	// The error text is rendered under the password field.
	ValidatePassword func(password string) error
}

// CredentialStep is a username/password/show-password fieldset for wizard
// steps. Embed it in a wizard and route the step's keys through HandleKey;
// the wizard decides what a submit means.
type CredentialStep struct {
	username      textinput.Model
	password      textinput.Model
	focus         CredFocus
	passwordErr   string
	validate      func(string) error
	usernameLabel string
	passwordLabel string
	passwordHint  string
}

// NewCredentialStep builds the username/password inputs. The password starts
// masked.
func NewCredentialStep(opts CredentialStepOptions) CredentialStep {
	if opts.CharLimit <= 0 {
		opts.CharLimit = 64
	}
	if opts.UsernameLabel == "" {
		opts.UsernameLabel = "Choose a username"
	}
	if opts.PasswordLabel == "" {
		opts.PasswordLabel = "Choose a password"
	}
	if opts.PasswordHint == "" {
		opts.PasswordHint = "at least 8 characters"
	}

	username := textinput.New()
	username.Placeholder = opts.UsernamePlaceholder
	username.CharLimit = opts.CharLimit
	username.Prompt = opts.UsernamePrompt
	if opts.Username != "" {
		username.SetValue(opts.Username)
	}

	password := textinput.New()
	password.Placeholder = opts.PasswordPlaceholder
	password.CharLimit = opts.CharLimit
	password.Prompt = opts.PasswordPrompt
	password.EchoMode = textinput.EchoPassword
	if opts.Password != "" {
		password.SetValue(opts.Password)
	}

	return CredentialStep{
		username:      username,
		password:      password,
		validate:      opts.ValidatePassword,
		usernameLabel: opts.UsernameLabel,
		passwordLabel: opts.PasswordLabel,
		passwordHint:  opts.PasswordHint,
	}
}

// Username returns the current username value.
func (c CredentialStep) Username() string { return c.username.Value() }

// Password returns the current password value.
func (c CredentialStep) Password() string { return c.password.Value() }

// SetUsername replaces the username value.
func (c *CredentialStep) SetUsername(v string) { c.username.SetValue(v) }

// SetPassword replaces the password value.
func (c *CredentialStep) SetPassword(v string) { c.password.SetValue(v) }

// FocusTarget reports which element currently has focus.
func (c CredentialStep) FocusTarget() CredFocus { return c.focus }

// PasswordErr returns the current validation message, empty when valid.
func (c CredentialStep) PasswordErr() string { return c.passwordErr }

// PasswordMasked reports whether the password renders masked.
func (c CredentialStep) PasswordMasked() bool {
	return c.password.EchoMode == textinput.EchoPassword
}

// Focus moves focus to the given element, clamping to the valid range and
// syncing the text input focus. Returns the blink command for the newly
// focused input (nil for the switch).
func (c *CredentialStep) Focus(target CredFocus) tea.Cmd {
	if target < CredFocusUsername {
		target = CredFocusUsername
	}
	if target > CredFocusShowPassword {
		target = CredFocusShowPassword
	}
	c.focus = target
	c.username.Blur()
	c.password.Blur()
	switch target {
	case CredFocusUsername:
		return c.username.Focus()
	case CredFocusPassword:
		return c.password.Focus()
	case CredFocusShowPassword:
		// The show-password switch has no text input to focus.
	}
	return nil
}

// HandleKey applies the shared credential-step key handling: tab/down and
// shift+tab/up move focus, enter advances from the username or submits from
// the password and the switch (after validation), left/right and space move
// the switch, and any other key types into the focused input. It reports
// submitted=true when the password passed validation and the step is
// complete — what a submit means is the embedding wizard's decision.
func (c *CredentialStep) HandleKey(msg tea.KeyPressMsg) (cmd tea.Cmd, submitted bool) {
	switch KeyString(msg) {
	case KeyEnter:
		if c.focus == CredFocusUsername {
			return c.Focus(CredFocusPassword), false
		}
		if !c.ValidatePassword() {
			if c.focus == CredFocusShowPassword {
				// Put the cursor where the error can be fixed.
				return c.Focus(CredFocusPassword), false
			}
			return nil, false
		}
		c.Blur()
		return nil, true
	case KeyTab, KeyDown:
		return c.Focus(c.focus + 1), false
	case KeyShiftTab, KeyUp:
		return c.Focus(c.focus - 1), false
	case "space", " ":
		if c.focus == CredFocusShowPassword {
			c.ToggleShowPassword()
			return nil, false
		}
	case KeyLeft, "h":
		if c.focus == CredFocusShowPassword {
			c.setShowPassword(false)
			return nil, false
		}
	case KeyRight, "l":
		if c.focus == CredFocusShowPassword {
			c.setShowPassword(true)
			return nil, false
		}
	}
	return c.updateInput(msg), false
}

// HandlePaste routes terminal (bracketed) paste into the focused input.
// Embedding wizards must call this for tea.PasteMsg — paste does not arrive
// as key presses, so HandleKey never sees it.
func (c *CredentialStep) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	return c.updateInput(msg)
}

// updateInput routes a typed key or paste to the focused input.
func (c *CredentialStep) updateInput(msg tea.Msg) tea.Cmd {
	switch c.focus {
	case CredFocusUsername:
		var cmd tea.Cmd
		c.username, cmd = c.username.Update(msg)
		return cmd
	case CredFocusPassword:
		c.passwordErr = ""
		var cmd tea.Cmd
		c.password, cmd = c.password.Update(msg)
		return cmd
	case CredFocusShowPassword:
		// The show-password switch swallows typed keys.
	}
	return nil
}

// ToggleShowPassword flips the password between masked and plain text.
func (c *CredentialStep) ToggleShowPassword() {
	c.setShowPassword(c.PasswordMasked())
}

// setShowPassword renders the password as plain text (true) or masked (false).
func (c *CredentialStep) setShowPassword(show bool) {
	if show {
		c.password.EchoMode = textinput.EchoNormal
		return
	}
	c.password.EchoMode = textinput.EchoPassword
}

// ValidatePassword runs the configured password check, storing the message in
// PasswordErr on failure. Returns true when the password is acceptable.
func (c *CredentialStep) ValidatePassword() bool {
	if c.validate == nil {
		c.passwordErr = ""
		return true
	}
	if err := c.validate(c.password.Value()); err != nil {
		c.passwordErr = err.Error()
		return false
	}
	c.passwordErr = ""
	return true
}

// Blur removes focus from both inputs, used when leaving the step.
func (c *CredentialStep) Blur() {
	c.username.Blur()
	c.password.Blur()
}

// Render writes the username/password/show-password block into b. The caller
// is responsible for the surrounding step heading and footer.
func (c CredentialStep) Render(b *strings.Builder) {
	labelStyle := lipgloss.NewStyle().Foreground(TextColor)
	errStyle := lipgloss.NewStyle().Foreground(ErrorColor)

	b.WriteString(labelStyle.Render(c.usernameLabel))
	b.WriteString("\n")
	b.WriteString(c.username.View())
	b.WriteString("\n\n")
	b.WriteString(labelStyle.Render(c.passwordLabel))
	if c.passwordHint != "" {
		b.WriteString(DimStyle.Render("  " + c.passwordHint))
	}
	b.WriteString("\n")
	b.WriteString(c.password.View())
	if c.passwordErr != "" {
		b.WriteString("\n")
		b.WriteString(errStyle.Render(c.passwordErr))
	}
	b.WriteString("\n\n")
	b.WriteString(NewSwitch(SwitchOptions{
		Label:   "Show password",
		On:      !c.PasswordMasked(),
		Focused: c.focus == CredFocusShowPassword,
	}).Render())
}

// FooterHint returns the shortcut bar for the step: navigation, the
// left/right hint while the switch has focus, and enter for submitLabel on
// every focus.
func (c CredentialStep) FooterHint(submitLabel string) string {
	if c.focus == CredFocusShowPassword {
		return ShortcutBar(
			Shortcut{
				Key:   "↑/↓/tab",
				Label: "Navigate",
			},
			Shortcut{
				Key:   "←/→",
				Label: "Select",
			},
			Shortcut{
				Key:   "enter",
				Label: submitLabel,
			},
		)
	}
	return ShortcutBar(
		Shortcut{
			Key:   "↑/↓/tab",
			Label: "Navigate",
		},
		Shortcut{
			Key:   "enter",
			Label: submitLabel,
		},
	)
}
