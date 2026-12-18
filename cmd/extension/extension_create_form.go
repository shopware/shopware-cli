package extension

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/extension/scaffolding"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui"
)

type summaryAction string

const (
	summaryActionProceed summaryAction = "proceed"
	summaryActionRestart summaryAction = "restart"
	summaryActionCancel  summaryAction = "cancel"

	noneLabel                 = "(none)"
	generatorDescriptionWidth = 75
)

var (
	errExtensionCreateCancelled = tracking.NewCancelled("extension creation cancelled")

	generatorDescriptionBoxStyle = lipgloss.NewStyle().
					Width(generatorDescriptionWidth).
					Border(lipgloss.NormalBorder()).
					BorderForeground(tui.BorderColor).
					Padding(0, 1)
)

func runCreateForm(opts *extension.CreateOptions) error {
	for {
		if err := runExtensionOptionsForm(opts); err != nil {
			return err
		}

		action, err := runSummaryConfirmation(opts)
		if err != nil {
			return err
		}

		switch action {
		case summaryActionProceed:
			return nil
		case summaryActionCancel:
			return errExtensionCreateCancelled
		case summaryActionRestart:
			continue
		}
	}
}

func runExtensionOptionsForm(opts *extension.CreateOptions) error {
	generatorSelect, generatorDescription := newGeneratorFields(&opts.Generators)

	group := huh.NewGroup(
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
			Validate(func(vendor string) error {
				if vendor == "" && !opts.Store {
					return nil
				}
				return extension.ValidateVendor(vendor)
			}),
		generatorSelect,
		generatorDescription,
	).Title("\nCREATING A SHOPWARE EXTENSION\n------------------------------\n")

	return huh.NewForm(group).WithTheme(tui.ShopwareTheme()).Run()
}

func runSummaryConfirmation(opts *extension.CreateOptions) (summaryAction, error) {
	action := summaryActionProceed

	group := huh.NewGroup(
		huh.NewNote().
			Title("Summary").
			Description(extensionSummary(opts)),
		huh.NewSelect[summaryAction]().
			Title("What would you like to do?").
			Options(
				huh.NewOption("Proceed", summaryActionProceed),
				huh.NewOption("Restart form", summaryActionRestart),
				huh.NewOption("Cancel", summaryActionCancel),
			).
			Value(&action),
	)

	if err := huh.NewForm(group).WithTheme(tui.ShopwareTheme()).Run(); err != nil {
		return "", err
	}

	return action, nil
}

func extensionSummary(opts *extension.CreateOptions) string {
	vendor := opts.Vendor
	if vendor == "" {
		vendor = noneLabel
	}

	store := "No"
	if opts.Store {
		store = "Yes"
	}

	extraOptions := noneLabel
	if len(opts.Generators) > 0 {
		extraOptions = "\n  - " + strings.Join(opts.Generators, "\n  - ")
	}

	return fmt.Sprintf(
		"Name: %s\nType: %s\nStore: %s\nVendor: %s\nExtra options: %s",
		opts.Name,
		opts.Type,
		store,
		vendor,
		extraOptions,
	)
}

func newGeneratorFields(selected *[]string) (huh.Field, huh.Field) {
	generators := scaffolding.Generators()
	titles := make([]string, 0, len(generators))
	descriptionsByTitle := make(map[string]string, len(generators))
	for _, g := range generators {
		titles = append(titles, g.Title)
		descriptionsByTitle[g.Title] = g.Description
	}

	multiSelect := huh.NewMultiSelect[string]().
		Title("Advanced Scaffolding Options").
		Description("Select optional scaffolding for your extension.").
		Options(huh.NewOptions(titles...)...).
		Value(selected)

	hoveredTitle, _ := multiSelect.Hovered()
	selector := &hoverTrackingMultiSelect{
		MultiSelect:  multiSelect,
		hoveredValue: &hoveredTitle,
	}

	descriptionNote := huh.NewNote().TitleFunc(func() string {
		return renderGeneratorDescription(hoveredTitle, descriptionsByTitle[hoveredTitle])
	}, &hoveredTitle)

	return selector, descriptionNote
}

func renderGeneratorDescription(title, description string) string {
	if title == "" {
		return ""
	}

	content := title
	if description != "" {
		content += "\n" + tui.DimStyle.Render(description)
	}

	return generatorDescriptionBoxStyle.Render(content)
}

// hoverTrackingMultiSelect wraps huh.MultiSelect to record the currently
// hovered option after each update so sibling fields (like the description
// note) can react to cursor movement.
type hoverTrackingMultiSelect struct {
	*huh.MultiSelect[string]
	hoveredValue *string
}

func (s *hoverTrackingMultiSelect) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	_, cmd := s.MultiSelect.Update(msg)
	if s.hoveredValue != nil {
		*s.hoveredValue, _ = s.Hovered()
	}
	return s, cmd
}
