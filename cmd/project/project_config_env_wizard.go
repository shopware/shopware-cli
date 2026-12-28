package project

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui"
)

const (
	envActionAdd    = "add"
	envActionEdit   = "edit"
	envActionList   = "list"
	envActionTest   = "test"
	envActionRemove = "remove"
	envActionExit   = "exit"
)

// errEnvBack reports that the user left a prompt with Escape or Ctrl+C. The menu takes
// it as "back", a subcommand as a cancelled run.
var errEnvBack = errors.New("prompt aborted")

var errEnvCancelled = tracking.NewCancelled("environment management cancelled")

// envWizard guides through the environment workflows, one environment at a
// time. The project config is read again before every step, because each step
// may have rewritten it.
type envWizard struct {
	cmd        *cobra.Command
	configPath string
	out        io.Writer

	// nextAction and nextName preselect the menu entry and the environment
	// when a step suggests its follow-up, e.g. testing after saving.
	nextAction string
	nextName   string
	// inMenu is set while the menu runs. A passed test then waits for the
	// user before the menu is drawn again, so the result is not overlooked.
	inMenu bool
	// notReady holds the environments whose last test in this run failed.
	notReady map[string]bool
}

func newEnvWizard(cmd *cobra.Command, configPath string) *envWizard {
	return &envWizard{
		cmd:        cmd,
		configPath: configPath,
		out:        cmd.OutOrStdout(),
		notReady:   map[string]bool{},
	}
}

// direct maps the outcome of a single workflow to the result of a subcommand.
func (w *envWizard) direct(err error) error {
	if errors.Is(err, errEnvBack) {
		return errEnvCancelled
	}
	if err != nil {
		return err
	}
	if len(w.notReady) > 0 {
		return errEnvNotReady
	}
	return nil
}

func (w *envWizard) run(groups ...*huh.Group) error {
	ctx := w.cmd.Context()
	form := huh.NewForm(groups...)
	err := form.WithProgramOptions(tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
		// Keep Escape available to the filter while searching a list.
		if press, ok := msg.(tea.KeyPressMsg); ok && press.Code == tea.KeyEscape {
			if field, ok := form.GetFocusedField().(interface{ GetFiltering() bool }); ok && field.GetFiltering() {
				return msg
			}
			return tea.KeyPressMsg{
				Code: 'c',
				Mod:  tea.ModCtrl,
			}
		}
		return msg
	})).
		WithTheme(tui.ShopwareTheme()).
		WithInput(w.cmd.InOrStdin()).
		WithOutput(w.cmd.ErrOrStderr()).
		RunWithContext(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, huh.ErrUserAborted) {
		return errEnvBack
	}
	return err
}

// displayPath shortens the config path to one relative to the working
// directory when the file lies below it.
func (w *envWizard) displayPath() string {
	cwd, err := os.Getwd()
	if err != nil {
		return w.configPath
	}
	if rel, err := filepath.Rel(cwd, w.configPath); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return w.configPath
}

func (w *envWizard) println(lines ...string) {
	for _, line := range lines {
		_, _ = fmt.Fprintln(w.out, line)
	}
}

func (w *envWizard) overviews() ([]environment.Overview, error) {
	project, err := environment.ReadProject(w.cmd.Context(), w.configPath)
	if err != nil {
		return nil, err
	}
	return environment.Overviews(project.Config, project.Store, time.Now()), nil
}

func (w *envWizard) menu() error {
	w.inMenu = true
	for {
		overviews, err := w.overviews()
		if err != nil {
			return err
		}

		w.println(tui.BoldText.Render("Environments"), envSummary(overviews), "")

		options := []huh.Option[string]{menuOption("Add environment", "Enter a name and configure the connection.", envActionAdd)}
		action := envActionAdd
		if len(overviews) > 0 {
			action = envActionTest
			options = append(options,
				menuOption("Edit environment", "Change the environment configuration.", envActionEdit),
				menuOption("Test environment", "Check connection, configuration, and capabilities.", envActionTest),
				menuOption("List environments", "Show targets and their last test results.", envActionList),
				menuOption("Remove environment", "Remove this environment from the project.", envActionRemove),
			)
		}
		options = append(options, menuOption("Exit", "", envActionExit))

		name := w.nextName
		if w.nextAction != "" {
			action = w.nextAction
		}
		w.nextAction, w.nextName = "", ""

		err = w.run(huh.NewGroup(huh.NewSelect[string]().
			Title("What do you want to do?").
			Description("Esc goes back or exits this menu.").
			Options(options...).
			Value(&action)))
		if errors.Is(err, errEnvBack) {
			return w.direct(nil)
		}
		if err != nil {
			return err
		}

		switch action {
		case envActionAdd:
			err = w.add(environment.Settings{}, false, false)
		case envActionEdit:
			err = w.edit("", "")
		case envActionTest:
			err = w.test(name)
		case envActionList:
			err = writeEnvironmentList(w.out, tui.TableFormatTable, overviews)
		case envActionRemove:
			err = w.remove("")
		case envActionExit:
			return w.direct(nil)
		}
		if err != nil && !errors.Is(err, errEnvBack) {
			return err
		}
		w.println()
	}
}

func menuOption(label, description, value string) huh.Option[string] {
	if description == "" {
		return huh.NewOption(label, value)
	}
	return huh.NewOption(fmt.Sprintf("%-20s %s", label, tui.DimText.Render(description)), value)
}

// envSummary renders "24 environments · 21 READY · 3 NOT READY".
func envSummary(overviews []environment.Overview) string {
	if len(overviews) == 0 {
		return "No environments yet."
	}

	ready := 0
	for _, overview := range overviews {
		if overview.Ready {
			ready++
		}
	}

	noun := "environments"
	if len(overviews) == 1 {
		noun = "environment"
	}
	parts := []string{fmt.Sprintf("%d %s", len(overviews), noun)}
	if ready > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", ready, tui.GreenText.Render("READY")))
	}
	if notReady := len(overviews) - ready; notReady > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", notReady, tui.YellowText.Render("NOT READY")))
	}
	return strings.Join(parts, " · ")
}

// pick asks for the environment an action applies to. A project with a single
// environment needs no question.
func (w *envWizard) pick(action, preselected string) (string, error) {
	overviews, err := w.overviews()
	if err != nil {
		return "", err
	}
	switch len(overviews) {
	case 0:
		return "", errors.New("cannot pick an environment: the project config has none, add one first")
	case 1:
		return overviews[0].Name, nil
	}

	nameWidth := 0
	for _, overview := range overviews {
		nameWidth = max(nameWidth, len(overview.Name))
	}

	selected := overviews[0].Name
	options := make([]huh.Option[string], 0, len(overviews))
	for _, overview := range overviews {
		status := tui.YellowText.Render("NOT READY")
		if overview.Ready {
			status = tui.GreenText.Render("READY") + "    "
		}
		label := fmt.Sprintf("%-*s  %-6s  %s  %s", nameWidth, overview.Name, overview.Type, status, tui.DimText.Render(overview.LastTest))
		options = append(options, huh.NewOption(label, overview.Name))
		if overview.Name == preselected {
			selected = preselected
		}
	}

	err = w.run(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Pick the environment to " + action).
			Description(fmt.Sprintf("%d environments · most recently tested first", len(overviews))).
			Options(options...).
			Height(min(len(options), 8) + 3).
			Value(&selected),
	))
	if err != nil {
		return "", err
	}
	return selected, nil
}

// test asks which environment to test; a name suggested by an earlier step
// comes preselected.
func (w *envWizard) test(suggested string) error {
	name, err := w.pick("test", suggested)
	if err != nil {
		return err
	}
	return w.testName(name)
}

// testName tests one environment and, when it is not ready, offers to edit
// it or to test it again.
func (w *envWizard) testName(name string) error {
	for {
		results, err := runEnvironmentTests(w.cmd, w.configPath, []string{name})
		if err != nil {
			return err
		}
		result := results[0]
		const again, edit, closeResult = "again", "edit", "close"

		if result.Ready {
			delete(w.notReady, name)
			if !w.inMenu {
				return nil
			}

			status := "READY"
			if result.Limited {
				status = "READY, limited"
			}
			next := closeResult
			err = w.run(huh.NewGroup(huh.NewSelect[string]().
				Title(fmt.Sprintf("%s is %s", name, status)).
				Options(huh.NewOption("Back to menu", closeResult), huh.NewOption("Test again", again)).
				Value(&next)))
			if errors.Is(err, errEnvBack) || (err == nil && next == closeResult) {
				return nil
			}
			if err != nil {
				return err
			}
			continue
		}
		w.notReady[name] = true

		next := edit
		err = w.run(huh.NewGroup(huh.NewSelect[string]().
			Title(name+" is NOT READY. What do you want to do?").
			Options(
				huh.NewOption("Edit "+name, edit),
				huh.NewOption("Test again", again),
				huh.NewOption("Close", closeResult),
			).
			Value(&next)))
		if errors.Is(err, errEnvBack) {
			return nil
		}
		if err != nil {
			return err
		}

		switch next {
		case edit:
			if err := w.edit(name, result.Fix); err != nil && !errors.Is(err, errEnvBack) {
				return err
			}
			return nil
		case closeResult:
			return nil
		}
	}
}

// remove confirms and removes one environment. Remote targets are confirmed
// by typing the name, because commands and deployments that point at them
// stop working.
func (w *envWizard) remove(name string) error {
	if name == "" {
		var err error
		if name, err = w.pick("remove", ""); err != nil {
			return err
		}
	}

	project, err := environment.ReadProject(w.cmd.Context(), w.configPath)
	if err != nil {
		return err
	}
	env, err := project.Config.ResolveEnvironment(name)
	if err != nil {
		return err
	}

	remote := env.Type == executor.TypeSSH
	kept := "The shop and its files are not deleted."
	if remote {
		kept = "The remote shop and its files are not deleted."
	}
	w.println(
		fmt.Sprintf("%s Remove %s from %s", tui.CheckWarn(), tui.BoldText.Render(name), w.displayPath()),
		"  "+tui.YellowText.Render(kept),
		"",
		fmt.Sprintf("  %-10s %s", "Target", environment.Target(env)),
	)
	if env.SSH != nil && env.SSH.Directory != "" {
		w.println(fmt.Sprintf("  %-10s %s", "Directory", env.SSH.Directory))
	}
	w.println("", "  These stop working for "+name+":", "  · commands run with -e "+name)
	if name == "local" {
		w.println("  · commands run without -e, which use local")
	}
	if remote {
		w.println("  · deployments to " + name)
	}
	w.println()

	if remote {
		typed := ""
		err = w.run(huh.NewGroup(huh.NewInput().
			Title(fmt.Sprintf("Type %q to confirm", name)).
			Description("Enter works once the name matches.").
			Validate(func(value string) error {
				if value != name {
					return fmt.Errorf("type %q to remove the environment, or press ctrl+c to keep it", name)
				}
				return nil
			}).
			Value(&typed)))
	} else {
		confirmed := false
		err = w.run(huh.NewGroup(huh.NewSelect[bool]().
			Title(fmt.Sprintf("Remove %s?", name)).
			Options(huh.NewOption("Keep", false), huh.NewOption("Remove", true)).
			Value(&confirmed)))
		if err == nil && !confirmed {
			err = errEnvBack
		}
	}
	if errors.Is(err, errEnvBack) {
		w.println(fmt.Sprintf("Kept %s.", name))
		return nil
	}
	if err != nil {
		return err
	}

	if err := removeEnvironment(project, name); err != nil {
		return err
	}
	delete(w.notReady, name)
	w.println(tui.SuccessLine("Removed "+name), "  "+tui.DimText.Render(kept))
	return nil
}

func portText(port int) string {
	if port == 0 {
		return ""
	}
	return strconv.Itoa(port)
}
