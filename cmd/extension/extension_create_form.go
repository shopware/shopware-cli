package extension

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"charm.land/huh/v2"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/extension/scaffolding"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui"
)

var extensionFormTheme = huh.ThemeFunc(func(isDark bool) *huh.Styles {
	s := huh.ThemeCharm(isDark)
	s.Focused.Title = s.Focused.Title.Foreground(tui.BlueColor)
	s.Blurred.Title = s.Blurred.Title.Foreground(tui.BlueColor)
	s.Group.Title = s.Group.Title.Foreground(tui.BlueColor)
	return s
})

func runValidatedForm(opts *extension.CreateOptions) error {
	for {
		if err := runExtensionOptionsForm(opts); err != nil {
			return err
		}

		choice := "proceed"
		summaryGroup := huh.NewGroup(
			huh.NewNote().Title("Summary").Description(extensionSummary(opts)),
			huh.NewSelect[string]().
				Title("What would you like to do?").
				Options(
					huh.NewOption("Proceed", "proceed"),
					huh.NewOption("Restart form", "restart"),
					huh.NewOption("Cancel", "cancel"),
				).
				Value(&choice),
		)
		if err := huh.NewForm(summaryGroup).WithTheme(extensionFormTheme).Run(); err != nil {
			return err
		}

		switch choice {
		case "proceed":
			return nil
		case "cancel":
			return tracking.NewCancelled("extension creation cancelled")
		}
	}
}

func extensionSummary(opts *extension.CreateOptions) string {
	vendor := opts.Vendor
	if vendor == "" {
		vendor = "(none)"
	}
	store := "No"
	if opts.Store {
		store = "Yes"
	}
	options := "(none)"
	if len(opts.Generators) > 0 {
		options = "\n  - " + strings.Join(opts.Generators, "\n  - ")
	}

	return fmt.Sprintf("Type: %s\nName: %s\nVendor: %s\nStore: %s\nExtra options: %s", opts.Type, opts.Name, vendor, store, options)
}

func runExtensionOptionsForm(opts *extension.CreateOptions) error {
	var fields []huh.Field

	fields = append(fields,
		huh.NewInput().
			Title("Extension Name").
			Description("Provide a name in PascalCase, e.g. MyExtension.").
			Placeholder("MyExtension").
			Value(&opts.Name).
			Validate(extension.ValidateName),
		huh.NewSelect[extension.ExtensionType]().
			Title("Extension Type").
			Description("Choose the type of extension you want to create.").
			Options(
				huh.NewOption("Plugin", extension.Plugin),
				huh.NewOption("Theme", extension.Theme),
			).
			Value(&opts.Type),
		huh.NewSelect[bool]().
			Title("Community Store").
			Description("If you plan to publish this extension in the Community Store, select 'Yes'.").
			Options(
				huh.NewOption("Yes", true),
				huh.NewOption("No", false),
			).
			Value(&opts.Store),
		huh.NewInput().
			Title("Vendor Prefix (Namespace)").
			Description("Optional, but required for the Community Store. Use PascalCase.").
			Placeholder("MyVendor").
			Value(&opts.Vendor).
			Validate(func(v string) error {
				if v == "" && !opts.Store {
					return nil
				}
				return extension.ValidateVendor(v)
			}),
	)

	multiSelect := huh.NewMultiSelect[string]().
		Title("Advanced Scaffolding Options").
		Description("Select optional scaffolding for your extension.").
		Options(huh.NewOptions(generatorNames()...)...).
		Value(&opts.Generators)

	focusedOption, _ := multiSelect.Hovered()

	fields = append(fields, &hoverSelect{
		MultiSelect: multiSelect,
		FocusedOption:        &focusedOption,
	})

	fields = append(fields, huh.NewNote().TitleFunc(func() string {
		var text string

		for _, generator := range scaffolding.Generators() {
			if generator.Title == focusedOption {
				descStyle := extensionFormTheme.Theme(tui.HasDarkBackground()).Focused.Description
				text = generator.Title + "\n" + descStyle.Render(generator.Description)
				break
			}
		}

		return lipgloss.NewStyle().
			Width(75).
			Border(lipgloss.NormalBorder()).
			BorderForeground(tui.BorderColor).
			Padding(0, 1).
			Render(text)
	}, &focusedOption))

	if len(fields) == 0 {
		return nil
	}

	group := huh.NewGroup(fields...).
		Title("\nCREATING A SHOPWARE EXTENSION\n------------------------------\n").
		WithTheme(extensionFormTheme)

	return huh.NewForm(group).WithTheme(extensionFormTheme).Run()
}

func generatorNames() []string {
	generators := scaffolding.Generators()
	names := make([]string, 0, len(generators))
	for _, generator := range generators {
			names = append(names, generator.Title)
	}
	return names
}

type hoverSelect struct {
    *huh.MultiSelect[string]
    FocusedOption *string
}

func (selectField *hoverSelect) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
    _, cmd := selectField.MultiSelect.Update(msg)
    *selectField.FocusedOption, _ = selectField.Hovered()
    return selectField, cmd
}