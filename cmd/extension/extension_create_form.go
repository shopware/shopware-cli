package extension

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"charm.land/bubbles/v2/key"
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
	// generatorHeaderHeight is the title and description line above the options.
	generatorHeaderHeight = 2
	entitySeparator       = ","

	createFormTitle = "\nCREATING A SHOPWARE EXTENSION\n------------------------------\n"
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

// newExtensionOptionsForm builds the form that fills opts and the raw input of
// the entity field.
func newExtensionOptionsForm(opts *extension.CreateOptions, entities *string) *huh.Form {
	// The generators scaffold plugin code, themes cannot use them.
	hideGenerators := func() bool { return opts.Type != extension.Plugin }
	hideEntities := func() bool { return hideGenerators() || !needsEntityNames(opts.Generators) }

	generatorSelect, generatorDescription := newGeneratorFields(&opts.Generators)

	optionsGroup := huh.NewGroup(
		huh.NewInput().
			Title("Extension Name").
			Description("Provide a name in PascalCase, e.g. MyExtension.").
			Placeholder("MyExtension").
			Value(&opts.Name).
			Validate(orPrefilled(&opts.Name, extension.ValidateName)),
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
			Validate(orPrefilled(&opts.Vendor, func(vendor string) error {
				if vendor == "" && !opts.Store {
					return nil
				}
				return extension.ValidateVendor(vendor)
			})),
	).Title(createFormTitle)

	generatorGroup := huh.NewGroup(
		&accessibleHideField{Field: generatorSelect, hide: hideGenerators},
		generatorDescription,
	).
		Title(createFormTitle).
		WithHideFunc(hideGenerators)

	entityGroup := huh.NewGroup(
		&accessibleHideField{Field: newEntityNamesField(opts, entities), hide: hideEntities},
	).
		Title(createFormTitle).
		WithHideFunc(hideEntities)

	return huh.NewForm(optionsGroup, generatorGroup, entityGroup).
		WithTheme(tui.ShopwareTheme()).
		WithKeyMap(newCreateFormKeyMap())
}

func runExtensionOptionsForm(opts *extension.CreateOptions) error {
	entities := strings.Join(opts.Entities, entitySeparator+" ")

	if err := newExtensionOptionsForm(opts, &entities).Run(); err != nil {
		return err
	}

	if opts.Type != extension.Plugin {
		opts.Generators = nil
	}

	opts.Entities = nil
	if needsEntityNames(opts.Generators) {
		names, err := parseEntityNames(entities)
		if err != nil {
			return err
		}

		opts.Entities = names
	}

	return nil
}

// orPrefilled accepts an empty line for a pre-filled value. In accessible mode
// huh validates the line before it falls back to the current value, so enter
// would not keep it. In the normal mode the value follows the typed text, so a
// cleared input is still validated.
func orPrefilled(current *string, validate func(string) error) func(string) error {
	return func(value string) error {
		if value == "" && *current != "" {
			return nil
		}

		return validate(value)
	}
}

// newCreateFormKeyMap makes esc go back. While a select is filtered, esc still
// ends or clears the filter first.
func newCreateFormKeyMap() *huh.KeyMap {
	back := key.NewBinding(key.WithKeys(tui.KeyEsc, tui.KeyShiftTab), key.WithHelp(tui.KeyEsc, "back"))

	keyMap := huh.NewDefaultKeyMap()
	keyMap.Input.Prev = back
	keyMap.Select.Prev = back
	keyMap.MultiSelect.Prev = back
	keyMap.Note.Prev = back

	return keyMap
}

func newEntityNamesField(opts *extension.CreateOptions, entities *string) huh.Field {
	input := huh.NewInput().
		Title("Entity Names").
		Description("Provide one or more names in PascalCase, separated by commas.").
		Placeholder("ExampleEntity").
		Value(entities)

	return newBackNavigableInput(input, orPrefilled(entities, func(value string) error {
		names, err := parseEntityNames(value)
		if err != nil {
			return err
		}

		return scaffolding.ValidateEntityTables(scaffolding.DeriveClassName(opts.Vendor, opts.Name), names)
	}))
}

// needsEntityNames reports whether one of the selected generators takes entity
// names as arguments.
func needsEntityNames(selected []string) bool {
	generatorsByTitle := scaffolding.GeneratorsByTitle()
	for _, title := range selected {
		if generatorsByTitle[title].Args != "" {
			return true
		}
	}

	return false
}

// parseEntityNames splits the comma separated input of the entity field.
func parseEntityNames(input string) ([]string, error) {
	var names []string

	for name := range strings.SplitSeq(input, entitySeparator) {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}

		names = append(names, name)
	}

	if len(names) == 0 {
		return nil, errors.New("at least one entity name is required")
	}

	if err := scaffolding.ValidateEntityNames(names); err != nil {
		return nil, err
	}

	return names, nil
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

	err := huh.NewForm(group).
		WithTheme(tui.ShopwareTheme()).
		Run()
	if err != nil {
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

	summary := fmt.Sprintf(
		"Name: %s\nType: %s\nStore: %s\nVendor: %s\nExtra options: %s",
		opts.Name,
		opts.Type,
		store,
		vendor,
		extraOptions,
	)

	if len(opts.Entities) > 0 {
		summary += "\nEntities: " + strings.Join(opts.Entities, entitySeparator+" ")
	}

	return summary
}

func newGeneratorFields(selected *[]string) (huh.Field, huh.Field) {
	generators := scaffolding.Generators()
	titles := make([]string, 0, len(generators))
	descriptionsByTitle := make(map[string]string, len(generators))
	descriptionHeight := 0
	for _, g := range generators {
		titles = append(titles, g.Title)
		descriptionsByTitle[g.Title] = g.Description
		descriptionHeight = max(descriptionHeight, lipgloss.Height(renderGeneratorDescription(g.Title, g.Description)))
	}

	multiSelect := huh.NewMultiSelect[string]().
		Title("Advanced Scaffolding Options").
		Description("Select optional scaffolding for your extension.").
		Options(huh.NewOptions(titles...)...).
		// huh panics when the cursor moves while the filter matches nothing.
		Filterable(false).
		Value(selected)

	hoveredTitle, _ := multiSelect.Hovered()
	selector := &hoverTrackingMultiSelect{
		MultiSelect:  multiSelect,
		hoveredValue: &hoveredTitle,
		fullHeight:   len(titles) + generatorHeaderHeight,
	}

	// huh sizes the page before the note's text is loaded, so reserve the space
	// of the longest description.
	descriptionNote := huh.NewNote().Height(descriptionHeight).TitleFunc(func() string {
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
	fullHeight   int
}

// WithWidth restores the full height, as huh calls it on every resize before
// it measures the page and shrinks fields that do not fit. Without an explicit
// height, huh hides as many options as the title and description take lines.
func (s *hoverTrackingMultiSelect) WithWidth(width int) huh.Field {
	s.Height(s.fullHeight)
	s.MultiSelect.WithWidth(width)
	return s
}

func (s *hoverTrackingMultiSelect) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	_, cmd := s.MultiSelect.Update(msg)
	if s.hoveredValue != nil {
		*s.hoveredValue, _ = s.Hovered()
	}
	return s, cmd
}

// backNavigableInput wraps huh.Input so an invalid value does not block going
// back to the previous group. huh validates on blur in either direction and
// refuses to leave a group with errors, which traps the user on the page.
// Going forward stays guarded: huh.Input validates before it moves on.
type backNavigableInput struct {
	*huh.Input
	blurring bool
}

func newBackNavigableInput(input *huh.Input, validate func(string) error) *backNavigableInput {
	field := &backNavigableInput{Input: input}
	input.Validate(func(value string) error {
		if field.blurring {
			return nil
		}
		return validate(value)
	})

	return field
}

func (i *backNavigableInput) Blur() tea.Cmd {
	i.blurring = true
	defer func() { i.blurring = false }()

	return i.Input.Blur()
}

// Update returns the wrapper, otherwise the group would replace it with the
// embedded input.
func (i *backNavigableInput) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	_, cmd := i.Input.Update(msg)
	return i, cmd
}

// accessibleHideField skips a field of a hidden group in accessible mode, which
// huh uses for TERM=dumb. That mode prompts for every field and ignores the
// hide functions of the groups.
type accessibleHideField struct {
	huh.Field
	hide func() bool
}

func (f *accessibleHideField) RunAccessible(w io.Writer, r io.Reader) error {
	if f.hide() {
		return nil
	}

	return f.Field.RunAccessible(w, r)
}

// Update returns the wrapper, otherwise the group would replace it with the
// wrapped field.
func (f *accessibleHideField) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	_, cmd := f.Field.Update(msg)
	return f, cmd
}
