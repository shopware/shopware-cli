package project

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"charm.land/huh/v2"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/tui"
)

// add asks for every setting missing from input, saves the environment and
// offers to test it. testDecided skips that question.
func (w *envWizard) add(input environment.Settings, testDecided, test bool) error {
	project, err := environment.ReadProject(w.cmd.Context(), w.configPath)
	if err != nil {
		return err
	}

	askOptional := !input.HasOptional()
	setOptional := false
	port := ""
	var groups []*huh.Group

	if input.Name == "" {
		groups = append(groups, huh.NewGroup(huh.NewInput().
			Title("Environment name").
			Description("Letters, numbers and dashes. Has to be unique.").
			Validate(validateNewName(project, "")).
			Value(&input.Name)))
	}
	if input.URL == "" {
		groups = append(groups, huh.NewGroup(huh.NewInput().
			Title("URL").
			Description("Shop URL of the environment, e.g. https://preprod.example.com").
			Validate(tui.ValidateHTTPURL).
			Value(&input.URL)))
	}
	if input.Host == "" {
		groups = append(groups, huh.NewGroup(huh.NewInput().
			Title("Host").
			Description("SSH host name. Enter alone takes the host of the URL.").
			PlaceholderFunc(func() string { return environment.HostOfURL(input.URL) }, &input.URL).
			Validate(func(value string) error {
				if value == "" && environment.HostOfURL(input.URL) != "" {
					return nil
				}
				return environment.ValidateHost(value)
			}).
			Value(&input.Host)))
	}
	if input.Directory == "" {
		groups = append(groups, huh.NewGroup(huh.NewInput().
			Title("Directory").
			Description("Absolute path of the Shopware project on the remote host. For deployments, the path of the active release symlink.").
			Validate(shop.ValidateSSHDirectory).
			Value(&input.Directory)))
	}
	if askOptional {
		groups = append(groups,
			huh.NewGroup(huh.NewSelect[bool]().
				Title("Optional settings").
				Description("Without them, ssh connects as a plain \"ssh <host>\" does:\n"+
					"  User           the user of your ~/.ssh/config, else your local user name\n"+
					"  Port           the port of your ~/.ssh/config, else 22\n"+
					"  Identity file  the key of your ~/.ssh/config, else the ssh agent and your default keys\n"+
					"  PHP binary     \"php\" on the PATH of the remote host").
				Options(huh.NewOption("Use defaults", false), huh.NewOption("Set them now", true)).
				Value(&setOptional)),
			huh.NewGroup(
				huh.NewInput().Title("User").Placeholder("from ~/.ssh/config, else your local user name").Validate(tui.ValidateSingleLine).Value(&input.User),
				huh.NewInput().Title("Port").Placeholder("from ~/.ssh/config, else 22").Validate(tui.OptionalValidator(tui.ValidatePort)).Value(&port),
				huh.NewInput().Title("Identity file").Placeholder("from ~/.ssh/config, else the ssh agent and your default keys").Validate(tui.ValidateSingleLine).Value(&input.IdentityFile),
				huh.NewInput().Title("PHP binary").Placeholder("php on the remote PATH").Validate(tui.ValidateSingleLine).Value(&input.PHPBinary),
			).WithHideFunc(func() bool { return !setOptional }),
		)
	}

	if len(groups) > 0 {
		if err := w.run(groups...); err != nil {
			return err
		}
	}
	if input.Host == "" {
		input.Host = environment.HostOfURL(input.URL)
	}
	if err := environment.ValidateHost(input.Host); err != nil {
		return fmt.Errorf("cannot add environment %s: host: %w", input.Name, err)
	}
	if askOptional {
		if setOptional {
			input.Port, _ = strconv.Atoi(port)
		} else {
			// Values typed before going back to "Use defaults" do not count.
			input.User, input.Port, input.IdentityFile, input.PHPBinary = "", 0, "", ""
		}
	}

	if err := shop.AddEnvironment(w.configPath, input.Name, input.Config()); err != nil {
		return err
	}

	w.println(
		tui.SuccessLine(fmt.Sprintf("Saved %s to %s", input.Name, w.displayPath())),
		fmt.Sprintf("  %-10s %s", "Target", environment.Target(input.Config())),
		fmt.Sprintf("  %-10s %s  %s", "Status", tui.YellowText.Render("NOT READY"), tui.DimText.Render("not tested yet")),
		"",
	)

	return w.offerTest(input.Name, "not tested yet", testDecided, test)
}

// validateNewName accepts a valid environment name that is not taken yet.
// current is the name an edited environment already has.
func validateNewName(p *environment.Project, current string) func(string) error {
	return func(value string) error {
		if current != "" && value == current {
			return nil
		}
		if err := shop.ValidateEnvironmentName(value); err != nil {
			return err
		}
		if _, taken := p.Config.Environments[value]; taken {
			return fmt.Errorf("%q already exists, pick another name", value)
		}
		return nil
	}
}

// offerTest asks whether to test a saved environment now. Declining suggests
// the test as the next menu action.
func (w *envWizard) offerTest(name, pending string, decided, test bool) error {
	if !decided {
		test = true
		err := w.run(huh.NewGroup(huh.NewSelect[bool]().
			Title("Test it now?").
			Options(huh.NewOption("Yes", true), huh.NewOption("No", false)).
			Value(&test)))
		if errors.Is(err, errEnvBack) {
			test = false
		} else if err != nil {
			return err
		}
	}

	if test {
		return w.testName(name)
	}

	w.println(fmt.Sprintf("%s %s is saved, but %s: %s.", tui.CheckWarn(), name, tui.YellowText.Render("NOT READY"), pending))
	w.nextAction, w.nextName = envActionTest, name
	return nil
}

// envSettingField is one question of the edit form.
type envSettingField struct {
	setting  environment.Setting
	label    string
	value    *string
	fallback string
	validate func(string) error
}

// edit asks which settings of an environment to change, then for each new
// value. fix preselects the setting a failed test pointed at.
func (w *envWizard) edit(name string, fix environment.Setting) error {
	if name == "" {
		var err error
		if name, err = w.pick("edit", ""); err != nil {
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

	current, editable := environment.SettingsOf(name, env)
	edited := current
	port := portText(current.Port)

	fields := []envSettingField{
		{environment.SettingName, "Name", &edited.Name, "", validateNewName(project, name)},
		{environment.SettingURL, "URL", &edited.URL, "not set", tui.OptionalValidator(tui.ValidateHTTPURL)},
		{environment.SettingHost, "Host", &edited.Host, "", environment.ValidateHost},
		{environment.SettingDirectory, "Directory", &edited.Directory, "", shop.ValidateSSHDirectory},
		{environment.SettingUser, "User", &edited.User, "ssh default", tui.ValidateSingleLine},
		{environment.SettingPort, "Port", &port, "ssh default, 22", tui.OptionalValidator(tui.ValidatePort)},
		{environment.SettingIdentityFile, "Identity file", &edited.IdentityFile, "ssh default", tui.ValidateSingleLine},
		{environment.SettingPHPBinary, "PHP binary", &edited.PHPBinary, "php", tui.ValidateSingleLine},
	}
	fields = slices.DeleteFunc(fields, func(field envSettingField) bool { return !slices.Contains(editable, field.setting) })

	var selected []environment.Setting
	options := make([]huh.Option[environment.Setting], 0, len(fields))
	questions := make([]*huh.Group, 0, len(fields))
	for _, field := range fields {
		label := fmt.Sprintf("%-14s %s", field.label, tui.DimText.Render(cmp.Or(*field.value, field.fallback)))
		options = append(options, huh.NewOption(label, field.setting).Selected(field.setting == fix))
		if field.setting == fix {
			selected = append(selected, field.setting)
		}

		description := "Enter alone keeps it."
		switch {
		case field.setting == environment.SettingURL:
			description = "Enter alone keeps it. Empty removes it."
		case field.fallback != "":
			description = "Enter alone keeps it. Empty uses the default."
		}
		questions = append(questions, huh.NewGroup(huh.NewInput().
			Title(field.label).
			Description(description).
			Placeholder(field.fallback).
			Validate(field.validate).
			Value(field.value),
		).WithHideFunc(func() bool { return !slices.Contains(selected, field.setting) }))
	}

	groups := append([]*huh.Group{huh.NewGroup(huh.NewMultiSelect[environment.Setting]().
		Title(fmt.Sprintf("What do you want to change on %s?", name)).
		Description("Space toggles a setting. Enter continues to the selected settings.").
		Options(options...).
		Validate(func(values []environment.Setting) error {
			if len(values) == 0 {
				return errors.New("tick at least one setting with space")
			}
			return nil
		}).
		Value(&selected))}, questions...)
	if err := w.run(groups...); err != nil {
		return err
	}
	edited.Port, _ = strconv.Atoi(port)

	change, changed := envSettingsChange(current, edited, selected)
	if change.Empty() {
		w.println(fmt.Sprintf("Nothing changed on %s.", name))
		return nil
	}

	name, err = w.save(project, name, change)
	if err != nil {
		return err
	}
	w.println(changed...)
	w.println(fmt.Sprintf("  %-14s %s  %s", "Status", tui.YellowText.Render("NOT READY"), tui.DimText.Render("changed, not tested yet")), "")

	return w.offerTest(name, "changed, not tested yet", false, false)
}

// save writes a change and moves the remembered status along with a rename.
// It returns the name the environment has afterwards.
func (w *envWizard) save(project *environment.Project, name string, change shop.EnvironmentChange) (string, error) {
	if err := shop.UpdateEnvironment(w.configPath, name, change); err != nil {
		return name, err
	}
	if change.Name != nil && *change.Name != name {
		renamed := *change.Name
		if w.notReady[name] {
			delete(w.notReady, name)
			w.notReady[renamed] = true
		}
		w.println(tui.SuccessLine("Saved " + renamed))
		return renamed, project.Store.Rename(name, renamed)
	}
	w.println(tui.SuccessLine("Saved " + name))
	return name, nil
}

// envSettingsChange lists the selected settings that differ, so untouched
// keys of the config file stay exactly as they are. Answers of a setting that
// was unticked again do not count.
func envSettingsChange(before, after environment.Settings, selected []environment.Setting) (shop.EnvironmentChange, []string) {
	var change shop.EnvironmentChange
	var lines []string

	text := func(setting environment.Setting, label, old string, value *string, target **string) {
		if slices.Contains(selected, setting) && old != *value {
			*target = value
			lines = append(lines, fmt.Sprintf("  %-14s %s", label, cmp.Or(*value, "default")))
		}
	}
	text(environment.SettingName, "Name", before.Name, &after.Name, &change.Name)
	text(environment.SettingURL, "URL", before.URL, &after.URL, &change.URL)
	text(environment.SettingHost, "Host", before.Host, &after.Host, &change.Host)
	text(environment.SettingDirectory, "Directory", before.Directory, &after.Directory, &change.Directory)
	text(environment.SettingUser, "User", before.User, &after.User, &change.User)
	if slices.Contains(selected, environment.SettingPort) && before.Port != after.Port {
		change.Port = &after.Port
		lines = append(lines, fmt.Sprintf("  %-14s %s", "Port", cmp.Or(portText(after.Port), "default")))
	}
	text(environment.SettingIdentityFile, "Identity file", before.IdentityFile, &after.IdentityFile, &change.IdentityFile)
	text(environment.SettingPHPBinary, "PHP binary", before.PHPBinary, &after.PHPBinary, &change.PHPBinary)

	return change, lines
}
