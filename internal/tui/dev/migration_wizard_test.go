package dev

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/shyim/go-composer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/internal/tui/app"
)

func writeLockWithCore(t *testing.T, dir, phpRequire string) {
	t.Helper()
	testhelper.WriteFile(t, filepath.Join(dir, "composer.lock"), testhelper.ComposerLock(
		testhelper.LockPackage{
			Name:    "shopware/core",
			Version: "v6.6.10.0",
			Require: map[string]string{"php": phpRequire},
		},
	))
}

func TestResolvePHPVersions_NoLockFile(t *testing.T) {
	versions, idx, constraint := resolvePHPVersions(t.TempDir())
	assert.Equal(t, []string{"8.2", "8.3", "8.4", "8.5"}, versions)
	assert.Equal(t, len(versions)-1, idx)
	assert.Empty(t, constraint)
}

func TestResolvePHPVersions_FiltersByShopwareCore(t *testing.T) {
	dir := t.TempDir()
	writeLockWithCore(t, dir, "~8.2.0 || ~8.3.0")

	versions, idx, constraint := resolvePHPVersions(dir)
	assert.Equal(t, []string{"8.2", "8.3"}, versions)
	assert.Equal(t, 1, idx) // highest compatible
	assert.Equal(t, "~8.2.0 || ~8.3.0", constraint)
}

func TestResolvePHPVersions_NoMatchingVersionsFallsBackToAll(t *testing.T) {
	dir := t.TempDir()
	writeLockWithCore(t, dir, "^9.0")

	versions, idx, constraint := resolvePHPVersions(dir)
	// Constraint matches nothing → fall back to the full list so the user
	// can still pick something.
	assert.Equal(t, []string{"8.2", "8.3", "8.4", "8.5"}, versions)
	assert.Equal(t, len(versions)-1, idx)
	assert.Equal(t, "^9.0", constraint)
}

func TestMigrationWizardAdminUser_EnterOnUsernameFocusesPassword(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepAdminUser
	sg.Focus(tui.CredFocusUsername)

	out, _ := sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	assert.Equal(t, migrationStepAdminUser, out.step, "should stay on the admin account step")
	assert.Equal(t, tui.CredFocusPassword, out.FocusTarget())
	assert.Equal(t, tui.CredFocusPassword, out.FocusTarget())
}

func TestMigrationWizardAdminUser_ShortPasswordBlocksAdvance(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepAdminUser
	sg.Focus(tui.CredFocusPassword)
	sg.SetPassword("shopwar")

	out, _ := sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	assert.Equal(t, migrationStepAdminUser, out.step, "should stay on the admin account step")
	assert.NotEmpty(t, out.PasswordErr(), "should set a validation error")
}

func TestMigrationWizardAdminUser_ValidPasswordAdvances(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepAdminUser
	sg.Focus(tui.CredFocusPassword)
	sg.SetPassword("shopware")

	out, _ := sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	assert.Equal(t, migrationStepDockerPHP, out.step)
	assert.Empty(t, out.PasswordErr())
}

func TestMigrationWizardAdminUser_TypingClearsError(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepAdminUser
	sg.Focus(tui.CredFocusPassword)
	sg.SetPassword("short")
	sg, _ = sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	assert.NotEmpty(t, sg.PasswordErr())

	out, _ := sg.update(tea.KeyPressMsg(tea.Key{
		Code: 'x',
		Text: "x",
	}))
	assert.Empty(t, out.PasswordErr())
}

func TestMigrationWizardAdminUser_TabNavigatesFocus(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepAdminUser
	sg.Focus(tui.CredFocusUsername)

	sg, _ = sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
	}))
	assert.Equal(t, tui.CredFocusPassword, sg.FocusTarget())
	assert.Equal(t, tui.CredFocusPassword, sg.FocusTarget())

	sg, _ = sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
	}))
	assert.Equal(t, tui.CredFocusShowPassword, sg.FocusTarget())

	// Tab past the switch stays on the switch.
	sg, _ = sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyTab,
	}))
	assert.Equal(t, tui.CredFocusShowPassword, sg.FocusTarget())
}

func TestMigrationWizardAdminUser_SpaceOnSwitchTogglesEcho(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepAdminUser
	sg.Focus(tui.CredFocusShowPassword)

	sg, _ = sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeySpace,
	}))
	assert.False(t, sg.PasswordMasked())
	assert.Equal(t, migrationStepAdminUser, sg.step)

	sg, _ = sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeySpace,
	}))
	assert.True(t, sg.PasswordMasked())
}

func TestMigrationWizardAdminUser_EnterOnSwitchContinues(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepAdminUser
	sg.Focus(tui.CredFocusShowPassword)

	sg, _ = sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	assert.Equal(t, migrationStepDockerPHP, sg.step)
	assert.True(t, sg.PasswordMasked(), "enter must not toggle the switch")
}

func TestMigrationWizardReview_QuitButtonQuits(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepReview
	sg.confirmYes = false // user selected the "Quit" button

	m := Model{
		phase:           phaseMigrationWizard,
		migrationWizard: sg,
		config:          &shop.Config{},
		watchers:        make(map[string]*watcherHandle),
	}

	_, cmd := m.Update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	assert.NotNil(t, cmd, "Enter on Quit button should yield a cmd")
	_, isQuit := cmd().(tea.QuitMsg)
	assert.True(t, isQuit, "Enter on Quit button should emit tea.QuitMsg")
}

func TestMigrationWizardReview_SaveButtonDoesNotQuit(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepReview
	sg.confirmYes = true // user selected "Save & start"

	m := Model{
		phase:           phaseMigrationWizard,
		migrationWizard: sg,
		config:          &shop.Config{},
		projectRoot:     t.TempDir(),
		watchers:        make(map[string]*watcherHandle),
	}

	updated, cmd := m.Update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	// Should have transitioned to the done step, not quit.
	if cmd != nil {
		_, isQuit := cmd().(tea.QuitMsg)
		assert.False(t, isQuit, "Save button must not quit")
	}
	assert.Equal(t, migrationStepDone, updated.(Model).migrationWizard.step)
}

func TestMergeLocalProfilerSecrets(t *testing.T) {
	t.Run("copies blackfire and tideways onto runtime config", func(t *testing.T) {
		dst := &shop.Config{
			Docker: &shop.ConfigDocker{
				PHP: &shop.ConfigDockerPHP{
					Version:  "8.3",
					Profiler: "blackfire",
				},
			},
		}
		src := &shop.Config{
			Docker: &shop.ConfigDocker{
				PHP: &shop.ConfigDockerPHP{
					BlackfireServerID:    "id",
					BlackfireServerToken: "token",
					TidewaysAPIKey:       "key",
				},
			},
		}
		mergeLocalProfilerSecrets(dst, src)
		assert.Equal(t, "id", dst.Docker.PHP.BlackfireServerID)
		assert.Equal(t, "token", dst.Docker.PHP.BlackfireServerToken)
		assert.Equal(t, "key", dst.Docker.PHP.TidewaysAPIKey)
		// non-secret fields stay untouched
		assert.Equal(t, "8.3", dst.Docker.PHP.Version)
		assert.Equal(t, "blackfire", dst.Docker.PHP.Profiler)
	})

	t.Run("creates intermediate structs when missing on dst", func(t *testing.T) {
		dst := &shop.Config{}
		src := &shop.Config{
			Docker: &shop.ConfigDocker{
				PHP: &shop.ConfigDockerPHP{
					TidewaysAPIKey: "key",
				},
			},
		}
		mergeLocalProfilerSecrets(dst, src)
		assert.NotNil(t, dst.Docker)
		assert.NotNil(t, dst.Docker.PHP)
		assert.Equal(t, "key", dst.Docker.PHP.TidewaysAPIKey)
	})

	t.Run("nil src is a no-op", func(t *testing.T) {
		dst := &shop.Config{
			Docker: &shop.ConfigDocker{
				PHP: &shop.ConfigDockerPHP{
					Version: "8.4",
				},
			},
		}
		mergeLocalProfilerSecrets(dst, nil)
		assert.Equal(t, "8.4", dst.Docker.PHP.Version)
		assert.Empty(t, dst.Docker.PHP.BlackfireServerID)
	})
}

func TestEnsureDeploymentHelper_AddsWhenMissing(t *testing.T) {
	dir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(dir, "composer.json"), testhelper.ComposerJSON{
		Name:    "shopware/production",
		Require: map[string]string{"shopware/core": "^6.6"},
	}.String())

	changed, err := ensureDeploymentHelper(dir)
	assert.NoError(t, err)
	assert.True(t, changed)

	// Verify it was actually written
	out, err := os.ReadFile(filepath.Join(dir, "composer.json"))
	assert.NoError(t, err)
	assert.Contains(t, string(out), `"shopware/deployment-helper": "*"`)
}

func TestEnsureDeploymentHelper_NoOpWhenAlreadyInRequire(t *testing.T) {
	dir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(dir, "composer.json"), testhelper.ComposerJSON{
		Name:    "shopware/production",
		Require: map[string]string{"shopware/core": "^6.6", "shopware/deployment-helper": "^1.0"},
	}.String())

	changed, err := ensureDeploymentHelper(dir)
	assert.NoError(t, err)
	assert.False(t, changed)

	// Existing pin must not be overwritten
	out, err := os.ReadFile(filepath.Join(dir, "composer.json"))
	assert.NoError(t, err)
	assert.Contains(t, string(out), `"shopware/deployment-helper": "^1.0"`)
}

func TestEnsureDeploymentHelper_MovesRequireDevToRequire(t *testing.T) {
	dir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(dir, "composer.json"), testhelper.ComposerJSON{
		Name:       "shopware/production",
		Require:    map[string]string{"shopware/core": "^6.6"},
		RequireDev: map[string]string{"shopware/deployment-helper": "^1.0"},
	}.String())

	changed, err := ensureDeploymentHelper(dir)
	assert.NoError(t, err)
	assert.True(t, changed)
	c, err := composer.ReadJson(filepath.Join(dir, "composer.json"))
	require.NoError(t, err)
	assert.Equal(t, "^1.0", c.Require["shopware/deployment-helper"])
	assert.NotContains(t, c.RequireDev, "shopware/deployment-helper")
}

func TestEnsureDeploymentHelper_MissingComposerJson(t *testing.T) {
	changed, err := ensureDeploymentHelper(t.TempDir())
	assert.NoError(t, err)
	assert.False(t, changed)
}

func TestResolvePHPVersions_PlatformFallback(t *testing.T) {
	dir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(dir, "composer.lock"), testhelper.ComposerLock(
		testhelper.LockPackage{
			Name:    "shopware/platform",
			Version: "v6.5.0.0",
			Require: map[string]string{"php": ">=8.2"},
		},
	))

	versions, _, constraint := resolvePHPVersions(dir)
	assert.Equal(t, []string{"8.2", "8.3", "8.4", "8.5"}, versions)
	assert.Equal(t, ">=8.2", constraint)
}

func TestNewMigrationWizard(t *testing.T) {
	sg := newMigrationWizard("")
	assert.Equal(t, migrationStepWelcome, sg.step)
	// Without a composer.lock the wizard offers every supported PHP version
	// and defaults the cursor to the highest.
	assert.Equal(t, len(sg.phpVersions)-1, sg.phpCursor)
	assert.True(t, sg.confirmYes)
	assert.Equal(t, "http://127.0.0.1:8000", sg.url.Value())
	assert.Equal(t, "admin", sg.Username())
	assert.Equal(t, "shopware", sg.Password())
}

func TestMigrationWizardCurrentConfig(t *testing.T) {
	sg := newMigrationWizard("")
	sg.phpCursor = 2 // 8.4

	c := sg.currentConfig()
	assert.Equal(t, "http://127.0.0.1:8000", c.url)
	assert.Equal(t, "admin", c.username)
	assert.Equal(t, "shopware", c.password)
	assert.Equal(t, "8.4", c.phpVersion)
}

func TestMigrationWizardApplyToConfig(t *testing.T) {
	cfg := &shop.Config{}
	sg := newMigrationWizard("")
	sg.phpCursor = 2 // 8.4

	sg.applyToConfig(cfg)

	assert.Equal(t, shop.CompatibilityDevMode, cfg.CompatibilityDate)
	assert.Empty(t, cfg.URL, "must not write deprecated top-level url")
	assert.Nil(t, cfg.AdminApi, "must not write deprecated top-level admin_api")
	assert.NotNil(t, cfg.Environments)
	assert.NotNil(t, cfg.Environments["local"])
	assert.Equal(t, "docker", cfg.Environments["local"].Type)
	assert.Equal(t, "http://127.0.0.1:8000", cfg.Environments["local"].URL)
	assert.NotNil(t, cfg.Environments["local"].AdminApi)
	assert.Equal(t, "admin", cfg.Environments["local"].AdminApi.Username)
	assert.Equal(t, "shopware", cfg.Environments["local"].AdminApi.Password)
	assert.NotNil(t, cfg.Docker)
	assert.NotNil(t, cfg.Docker.PHP)
	assert.Equal(t, "8.4", cfg.Docker.PHP.Version)
	assert.Equal(t, "", cfg.Docker.PHP.Profiler)
}

func TestMigrationWizardApplyToConfig_PreservesExistingURL(t *testing.T) {
	cfg := &shop.Config{
		URL: "https://myshop.example.com",
	}
	sg := newMigrationWizard("")

	sg.applyToConfig(cfg)

	// Existing top-level url is left untouched; environments.local wins at resolve time.
	assert.Equal(t, "https://myshop.example.com", cfg.URL)
	assert.Equal(t, "http://127.0.0.1:8000", cfg.Environments["local"].URL)
}

func TestMigrationWizardViewSteps(t *testing.T) {
	sg := newMigrationWizard("")

	// Welcome should render without panic
	view := sg.viewContent()
	assert.Contains(t, view, "Docker")

	sg.step = migrationStepAdminUser
	sg.Focus(tui.CredFocusUsername)
	view = sg.viewContent()
	assert.Contains(t, view, "Choose a username")
	assert.Contains(t, view, "Choose a password")

	sg.step = migrationStepDockerPHP
	view = sg.viewContent()
	assert.Contains(t, view, "PHP")

	sg.step = migrationStepReview
	view = sg.viewContent()
	assert.Contains(t, view, "Review")

	sg.step = migrationStepDone
	view = sg.viewContent()
	assert.Contains(t, view, "saved")
}

func TestMigrationWizardWelcomeDefaultConfirmYes(t *testing.T) {
	suggest := newMigrationWizard("")
	assert.True(t, suggest.confirmYes)
}

func TestMigrationWizardViewDone_Success(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepDone

	view := sg.viewContent()
	assert.Contains(t, view, "Setup's complete!")
	assert.Contains(t, view, "Configuration saved")
	assert.Contains(t, view, "Press Enter to start the Docker containers")
}

func TestMigrationWizardViewDone_Error(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepDone
	sg.err = assert.AnError

	view := sg.viewContent()
	assert.Contains(t, view, "Configuration failed")
	// The success-only chrome must not leak into the error screen.
	assert.NotContains(t, view, "Setup's complete!")
	assert.NotContains(t, view, "Press Enter to start the Docker containers")
}

func TestMigrationWizardDockerPHPAdvancesToReview(t *testing.T) {
	sg := newMigrationWizard("")
	sg.step = migrationStepDockerPHP

	next, _ := sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	assert.Equal(t, migrationStepReview, next.step)
}

func TestMigrationWizardWelcome_EnterSetsStartedAt(t *testing.T) {
	sg := newMigrationWizard("")
	sg.confirmYes = true

	before := time.Now()
	next, _ := sg.update(tea.KeyPressMsg(tea.Key{
		Code: tea.KeyEnter,
	}))
	after := time.Now()

	assert.False(t, next.startedAt.IsZero(), "startedAt should be set after Enter on welcome")
	assert.False(t, next.startedAt.Before(before), "startedAt should not be before test start")
	assert.False(t, next.startedAt.After(after), "startedAt should not be after test end")
}

func TestMigrationWizardFitsA100x30Terminal(t *testing.T) {
	ctx := app.Context{
		Width:      100,
		Height:     30,
		MainHeight: 28,
	}

	for _, step := range []migrationStep{migrationStepWelcome, migrationStepAdminUser, migrationStepDockerPHP, migrationStepReview, migrationStepDone} {
		m := Model{
			phase:           phaseMigrationWizard,
			migrationWizard: newMigrationWizard(""),
		}
		m.migrationWizard.step = step

		view := m.View(ctx)
		assert.LessOrEqual(t, lipgloss.Height(view), ctx.MainHeight, "step %d", step)
		assert.LessOrEqual(t, lipgloss.Width(view), ctx.Width, "step %d", step)
	}
}
