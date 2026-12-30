package dev

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/shop/install"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/internal/tui/app"
)

func newTestInstallModel() Model {
	return Model{
		phase: phaseInstallPrompt,
		install: installWizard{
			CredentialStep: newInstallCredentialStep(),
			step:           installStepAsk,
			confirmYes:     true,
		},
	}
}

func keyMsg(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: code,
	})
}

func enterKey() tea.KeyPressMsg {
	return tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	})
}

func TestInstallStepAsk_LeftRightTogglesSelection(t *testing.T) {
	m := newTestInstallModel()
	m.install.confirmYes = true

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyRight,
	}))
	assert.False(t, updated.(Model).install.confirmYes)

	updated, _ = updated.(Model).updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyLeft,
	}))
	assert.True(t, updated.(Model).install.confirmYes)
}

func TestInstallStepAsk_TabTogglesSelection(t *testing.T) {
	m := newTestInstallModel()
	m.install.confirmYes = true

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
	}))
	assert.False(t, updated.(Model).install.confirmYes)

	updated, _ = updated.(Model).updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
	}))
	assert.True(t, updated.(Model).install.confirmYes)
}

func TestInstallStepAsk_EnterYesAdvancesToLanguage(t *testing.T) {
	m := newTestInstallModel()
	m.install.confirmYes = true

	updated, cmd := m.updateInstallPrompt(enterKey())
	mm := updated.(Model)
	assert.Equal(t, installStepLanguage, mm.install.step)
	assert.Equal(t, 0, mm.install.cursor)
	assert.Equal(t, phaseInstallPrompt, mm.phase)
	assert.Nil(t, cmd)
}

func TestInstallStepAsk_QuitKey(t *testing.T) {
	m := newTestInstallModel()
	_, cmd := m.updateInstallPrompt(keyMsg('q'))
	assert.NotNil(t, cmd)
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit)
}

func TestInstallStepLanguage_UpDownMovesCursor(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepLanguage
	m.install.cursor = 0

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyDown,
	}))
	assert.Equal(t, 1, updated.(Model).install.cursor)

	updated, _ = updated.(Model).updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyUp,
	}))
	assert.Equal(t, 0, updated.(Model).install.cursor)
}

func TestInstallStepLanguage_CursorClampedAtBounds(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepLanguage
	m.install.cursor = 0

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyUp,
	}))
	assert.Equal(t, 0, updated.(Model).install.cursor, "up at 0 should stay at 0")

	m2 := newTestInstallModel()
	m2.install.step = installStepLanguage
	m2.install.cursor = len(install.Languages) - 1
	updated, _ = m2.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyDown,
	}))
	assert.Equal(t, len(install.Languages)-1, updated.(Model).install.cursor)
}

func TestInstallStepLanguage_EnterSelectsLanguageAdvancesToCurrency(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepLanguage
	m.install.cursor = 2 // de-DE

	updated, _ := m.updateInstallPrompt(enterKey())
	mm := updated.(Model)
	assert.Equal(t, "de-DE", mm.install.language)
	assert.Equal(t, installStepCurrency, mm.install.step)
	assert.Equal(t, 0, mm.install.cursor)
}

func TestInstallStepCurrency_UpDownAndEnter(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCurrency
	m.install.cursor = 0

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyDown,
	}))
	assert.Equal(t, 1, updated.(Model).install.cursor)

	mm := updated.(Model)
	updated, cmd := mm.updateInstallPrompt(enterKey())
	out := updated.(Model)
	assert.Equal(t, "USD", out.install.currency)
	assert.Equal(t, installStepCredentials, out.install.step)
	assert.Equal(t, install.DefaultAdminUsername, out.install.Username())
	assert.Equal(t, "shopware", out.install.Password())
	assert.Equal(t, tui.CredFocusUsername, out.install.FocusTarget())
	assert.NotNil(t, cmd)
}

func TestInstallStepCurrency_CursorClampedAtBounds(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCurrency
	m.install.cursor = len(install.Currencies) - 1

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyDown,
	}))
	assert.Equal(t, len(install.Currencies)-1, updated.(Model).install.cursor)
}

func TestInstallStepCredentials_EnterOnUsernameFocusesPassword(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusUsername)
	m.install.SetUsername("custom-admin")

	updated, cmd := m.updateInstallPrompt(enterKey())
	mm := updated.(Model)
	assert.Equal(t, installStepCredentials, mm.install.step)
	assert.Equal(t, tui.CredFocusPassword, mm.install.FocusTarget())
	assert.NotNil(t, cmd)
}

func TestInstallStepCredentials_TypedKeysGoToUsername(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusUsername)
	m.install.SetUsername("")

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: 'x',
		Text: "x",
	}))
	mm := updated.(Model)
	assert.Equal(t, installStepCredentials, mm.install.step)
	assert.Equal(t, "x", mm.install.Username())
}

func TestInstallStepCredentials_TabFromUsernameFocusesPassword(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusUsername)

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
	}))
	mm := updated.(Model)
	assert.Equal(t, tui.CredFocusPassword, mm.install.FocusTarget())
}

func TestInstallStepCredentials_TabFromPasswordFocusesSwitch(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusPassword)

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
	}))
	mm := updated.(Model)
	assert.Equal(t, tui.CredFocusShowPassword, mm.install.FocusTarget())
}

func TestInstallStepCredentials_DownFromPasswordFocusesSwitch(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusPassword)

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyDown,
	}))
	assert.Equal(t, tui.CredFocusShowPassword, updated.(Model).install.FocusTarget())
}

func TestInstallStepCredentials_ShiftTabFromSwitchFocusesPassword(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusShowPassword)

	updated, cmd := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
		Mod:  tea.ModShift,
	}))
	mm := updated.(Model)
	assert.Equal(t, tui.CredFocusPassword, mm.install.FocusTarget())
	assert.NotNil(t, cmd)
}

func TestInstallStepCredentials_UpFromSwitchFocusesPassword(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusShowPassword)

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyUp,
	}))
	mm := updated.(Model)
	assert.Equal(t, tui.CredFocusPassword, mm.install.FocusTarget())
}

func TestInstallStepCredentials_NavigationClampsAtBounds(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusUsername)

	// Up/shift-tab at the first element should stay on username.
	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyUp,
	}))
	assert.Equal(t, tui.CredFocusUsername, updated.(Model).install.FocusTarget())

	// Tab past the switch should stay on the switch.
	m2 := newTestInstallModel()
	m2.install.step = installStepCredentials
	m2.install.Focus(tui.CredFocusShowPassword)
	updated, _ = m2.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
	}))
	assert.Equal(t, tui.CredFocusShowPassword, updated.(Model).install.FocusTarget())
}

func TestInstallStepCredentials_SpaceOnSwitchTogglesEcho(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusShowPassword)

	updated, _ := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeySpace,
	}))
	mm := updated.(Model)
	assert.False(t, mm.install.PasswordMasked())
	assert.Equal(t, installStepCredentials, mm.install.step, "should stay on credentials step")

	updated, _ = mm.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: tea.KeySpace,
	}))
	assert.True(t, updated.(Model).install.PasswordMasked())
}

func TestInstallStepCredentials_EnterOnSwitchStartsInstall(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.SetPassword("shopware")
	m.install.Focus(tui.CredFocusShowPassword)

	updated, _ := m.updateInstallPrompt(enterKey())
	mm := updated.(Model)
	assert.Equal(t, phaseInstalling, mm.phase)
	assert.True(t, mm.install.PasswordMasked(), "enter must not toggle the switch")
}

func TestInstallProgressShowsResumeNotice(t *testing.T) {
	ctx := app.Context{
		Width:      100,
		Height:     30,
		MainHeight: 28,
	}

	for _, resume := range []bool{false, true} {
		m := newTestInstallModel()
		m.projectRoot = t.TempDir()
		if resume {
			_, err := install.MarkPending(m.projectRoot)
			require.NoError(t, err)
		}

		updated, _ := m.startInstall()
		view := ansi.Strip(updated.(Model).View(ctx))
		if resume {
			assert.Contains(t, view, install.ResumeNotice)
		} else {
			assert.NotContains(t, view, install.ResumeNotice)
		}
	}

	small := app.Context{
		Width:      60,
		Height:     20,
		MainHeight: 18,
	}
	m := newTestInstallModel()
	m.projectRoot = t.TempDir()
	_, err := install.MarkPending(m.projectRoot)
	require.NoError(t, err)

	updated, _ := m.startInstall()
	view := updated.(Model).View(small)
	assert.LessOrEqual(t, lipgloss.Height(view), small.MainHeight)
	assert.Contains(t, ansi.Strip(view), install.Steps[len(install.Steps)-1].Label)
}

func TestInstallStepCredentials_SwitchFocusedSwallowsTypedKeys(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusShowPassword)
	m.install.SetPassword("orig")

	updated, cmd := m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: 'x',
		Text: "x",
	}))
	mm := updated.(Model)
	assert.Equal(t, "orig", mm.install.Password(), "switch-focused state must not forward typing to input")
	assert.Nil(t, cmd)
}

func TestInstallStepCredentials_EnterWithShortPasswordBlocks(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusPassword)
	m.install.SetPassword("shopwar")

	updated, cmd := m.updateInstallPrompt(enterKey())
	mm := updated.(Model)
	assert.Equal(t, installStepCredentials, mm.install.step, "should stay on the credentials step")
	assert.Equal(t, phaseInstallPrompt, mm.phase, "should not start installing")
	assert.NotEmpty(t, mm.install.PasswordErr(), "should set a validation error")
	assert.Nil(t, cmd)
}

func TestInstallStepCredentials_EnterWithValidPasswordStartsInstall(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusPassword)
	m.install.SetPassword("shopware")

	updated, cmd := m.updateInstallPrompt(enterKey())
	mm := updated.(Model)
	assert.Equal(t, phaseInstalling, mm.phase)
	assert.Empty(t, mm.install.PasswordErr())
	assert.NotNil(t, cmd)
}

func TestInstallStepCredentials_TypingClearsError(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusPassword)
	m.install.SetPassword("short")
	updated, _ := m.updateInstallPrompt(enterKey())
	m = updated.(Model)
	assert.NotEmpty(t, m.install.PasswordErr())

	updated, _ = m.updateInstallPrompt(tea.KeyPressMsg(tea.Key{
		Code: 'x',
		Text: "x",
	}))
	assert.Empty(t, updated.(Model).install.PasswordErr())
}

func TestRenderInstallPrompt_PasswordErrorShown(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusPassword)
	m.install.SetPassword("short")
	updated, _ := m.updateInstallPrompt(enterKey())
	m = updated.(Model)

	var b strings.Builder
	m.renderInstallPrompt(&b, 0)
	assert.Contains(t, b.String(), "password must be at least 8 characters long")
}

func TestRenderInstallPrompt_AllStepsDoNotPanic(t *testing.T) {
	m := newTestInstallModel()

	steps := []struct {
		step    installStep
		expects []string
	}{
		{installStepAsk, []string{"Shopware is not initialized yet", "Initialize now"}},
		{installStepLanguage, []string{"Step 1/3", "Default Language"}},
		{installStepCurrency, []string{"Step 2/3", "Default Currency"}},
		{installStepCredentials, []string{"Step 3/3", "Admin Account", "Choose a username", "Choose a password"}},
	}

	for _, s := range steps {
		m.install.step = s.step
		var b strings.Builder
		assert.NotPanics(t, func() {
			m.renderInstallPrompt(&b, 0)
		})
		out := b.String()
		for _, want := range s.expects {
			assert.Contains(t, out, want, "step %d view should contain %q", s.step, want)
		}
	}
}

func TestInstallFooterHint_PerStep(t *testing.T) {
	m := newTestInstallModel()

	m.install.step = installStepAsk
	assert.Contains(t, m.installFooterHint(), "Confirm")

	m.install.step = installStepLanguage
	assert.Contains(t, m.installFooterHint(), "Select")

	m.install.step = installStepCurrency
	assert.Contains(t, m.installFooterHint(), "Select")

	m.install.step = installStepCredentials
	m.install.Focus(tui.CredFocusPassword)
	assert.Contains(t, m.installFooterHint(), "Install")
	assert.Contains(t, m.installFooterHint(), "Navigate")

	m.install.Focus(tui.CredFocusShowPassword)
	assert.Contains(t, m.installFooterHint(), "←/→")
	assert.Contains(t, m.installFooterHint(), "Navigate")
}

func TestInstallFooterHint_UnknownStepReturnsEmpty(t *testing.T) {
	m := newTestInstallModel()
	m.install.step = installStep(999)
	assert.Empty(t, m.installFooterHint())
}

func TestInstallPromptFitsSmallTerminals(t *testing.T) {
	sizes := []app.Context{
		{
			Width:      80,
			Height:     24,
			MainHeight: 22,
		},
		{
			Width:      100,
			Height:     30,
			MainHeight: 28,
		},
	}
	steps := []struct {
		step   installStep
		cursor int
	}{
		{installStepAsk, 0},
		{installStepLanguage, len(install.Languages) - 1},
		{installStepCurrency, len(install.Currencies) - 1},
		{installStepCredentials, 0},
	}

	for _, ctx := range sizes {
		for _, s := range steps {
			m := newTestInstallModel()
			m.install.step = s.step
			m.install.cursor = s.cursor

			view := m.View(ctx)
			assert.LessOrEqual(t, lipgloss.Height(view), ctx.MainHeight, "step %d at %dx%d", s.step, ctx.Width, ctx.Height)
			assert.LessOrEqual(t, lipgloss.Width(view), ctx.Width, "step %d at %dx%d", s.step, ctx.Width, ctx.Height)

			// Every line of the prompt, including the selected option and the buttons, is on screen.
			_, cardHeight := phaseCardBounds(ctx)
			var prompt strings.Builder
			m.renderInstallPrompt(&prompt, tui.PhaseCardContentRows(cardHeight))
			plainView := ansi.Strip(view)
			for _, line := range strings.Split(ansi.Strip(prompt.String()), "\n") {
				if line = strings.TrimSpace(line); line != "" {
					assert.Contains(t, plainView, line, "step %d at %dx%d", s.step, ctx.Width, ctx.Height)
				}
			}
		}
	}
}

func TestInstallListRows(t *testing.T) {
	assert.Equal(t, 0, installListRows(0, 13), "unbounded shows all")
	assert.Equal(t, 0, installListRows(18, 13), "all options fit")
	assert.Equal(t, 10, installListRows(17, 13))
	assert.Equal(t, 3, installListRows(6, 13), "never fewer than three options")
}
