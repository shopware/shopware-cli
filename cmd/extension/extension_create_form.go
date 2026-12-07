package extension

import (
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"charm.land/huh/v2"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/extension/scaffolding"
	"github.com/shopware/shopware-cli/internal/tui"
)

func runValidatedForm(opts *extension.CreateOptions) error {
	var fields []huh.Field

	fields = append(fields,
		huh.NewSelect[extension.ExtensionType]().
			Title("Extension Type").
			Description("Choose the type of extension you want to create.").
			Options(
				huh.NewOption("Plugin", extension.Plugin),
				huh.NewOption("Theme", extension.Theme),
			).
			Value(&opts.Type),
		huh.NewInput().
			Title("Vendor Prefix (Namespace)").
			Description("Provide a vendor prefix in PascalCase. This will be used as a namespace and as prefix.").
			Placeholder("MyVendor").
			Value(&opts.Vendor).
			Validate(extension.ValidateVendor),
		huh.NewInput().
			Title("Extension Name").
			Description("Provide a name in PascalCase, e.g. MyExtension.").
			Placeholder("MyExtension").
			Value(&opts.Name).
			Validate(extension.ValidateName),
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
				text = generator.Title + "\n" + generator.Help
				break
			}
		}

		return lipgloss.NewStyle().
			Width(100).
			Border(lipgloss.NormalBorder()).
			Padding(0, 1).
			Render(text)
	}, &focusedOption))

	fields = append(fields, huh.NewConfirm())

	if len(fields) == 0 {
		return nil
	}

	theme := huh.ThemeFunc(func(isDark bool) *huh.Styles {
		s := huh.ThemeCharm(isDark)
		s.Focused.Title = s.Focused.Title.Foreground(tui.BlueColor)
		s.Blurred.Title = s.Blurred.Title.Foreground(tui.BlueColor)
		s.Group.Title = s.Group.Title.Foreground(tui.BlueColor)
		return s
	})

	group := huh.NewGroup(fields...).
		Title("CREATING A SHOPWARE EXTENSION\n------------------------------").
		WithTheme(theme)

	return huh.NewForm(group).WithTheme(theme).Run()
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