package extension

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/extension/scaffolding"
)

func TestExtensionSummary(t *testing.T) {
	opts := &extension.CreateOptions{
		Name: "Example", Vendor: "Acme", Type: extension.Plugin, Store: true,
		Generators: []string{"Custom Command", "Plugin Config"},
	}
	assert.Equal(t, "Name: Example\nType: plugin\nStore: Yes\nVendor: Acme\nExtra options: \n  - Custom Command\n  - Plugin Config", extensionSummary(opts))

	opts = &extension.CreateOptions{Name: "Example", Type: extension.Theme}
	assert.Equal(t, "Name: Example\nType: theme\nStore: No\nVendor: (none)\nExtra options: (none)", extensionSummary(opts))

	opts = &extension.CreateOptions{
		Name: "Example", Type: extension.Plugin,
		Generators: []string{"Custom Entities"},
		Entities:   []string{"ExampleEntity", "SecondEntity"},
	}
	assert.Equal(
		t,
		"Name: Example\nType: plugin\nStore: No\nVendor: (none)\nExtra options: \n  - Custom Entities\nEntities: ExampleEntity, SecondEntity",
		extensionSummary(opts),
	)
}

func TestRenderGeneratorDescription(t *testing.T) {
	t.Run("empty title returns empty string", func(t *testing.T) {
		assert.Empty(t, renderGeneratorDescription("", "Some description"))
	})

	t.Run("renders title and description", func(t *testing.T) {
		rendered := renderGeneratorDescription("Custom Command", "Creates a console command.")
		assert.Contains(t, rendered, "Custom Command")
		assert.Contains(t, rendered, "Creates a console command.")
	})

	t.Run("renders title without description", func(t *testing.T) {
		rendered := renderGeneratorDescription("Custom Command", "")
		assert.Contains(t, rendered, "Custom Command")
	})
}

func TestHoverTrackingMultiSelect(t *testing.T) {
	t.Run("tracks hovered option on navigation", func(t *testing.T) {
		multiSelect := huh.NewMultiSelect[string]().
			Options(huh.NewOptions("First", "Second")...)
		multiSelect.WithKeyMap(huh.NewDefaultKeyMap())
		multiSelect.Focus()

		hovered, ok := multiSelect.Hovered()
		require.True(t, ok)
		require.Equal(t, "First", hovered)

		selector := &hoverTrackingMultiSelect{
			MultiSelect:  multiSelect,
			hoveredValue: &hovered,
		}

		selector.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		assert.Equal(t, "Second", hovered)

		selector.Update(tea.KeyPressMsg{Code: tea.KeyUp})
		assert.Equal(t, "First", hovered)
	})

	t.Run("does not panic when hoveredValue is nil", func(t *testing.T) {
		selector := &hoverTrackingMultiSelect{
			MultiSelect: huh.NewMultiSelect[string]().Options(huh.NewOptions("First")...),
		}

		assert.NotPanics(t, func() {
			selector.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		})
	})
}

func TestNewGeneratorFields(t *testing.T) {
	var selected []string
	selectorField, descriptionField := newGeneratorFields(&selected)

	selector, ok := selectorField.(*hoverTrackingMultiSelect)
	require.True(t, ok)
	require.NotNil(t, descriptionField)

	generators := scaffolding.Generators()
	require.NotEmpty(t, generators)

	hovered, ok := selector.Hovered()
	require.True(t, ok)
	assert.Equal(t, generators[0].Title, hovered)
}

func TestNeedsEntityNames(t *testing.T) {
	assert.False(t, needsEntityNames(nil))
	assert.False(t, needsEntityNames([]string{"Custom Command", "Plugin Config"}))
	assert.True(t, needsEntityNames([]string{"Custom Command", "Custom Entities"}))
}

func TestParseEntityNames(t *testing.T) {
	t.Run("splits and trims the input", func(t *testing.T) {
		names, err := parseEntityNames(" ExampleEntity , SecondEntity,")
		require.NoError(t, err)
		assert.Equal(t, []string{"ExampleEntity", "SecondEntity"}, names)
	})

	t.Run("empty input is rejected", func(t *testing.T) {
		_, err := parseEntityNames("  , ")
		assert.EqualError(t, err, "at least one entity name is required")
	})

	t.Run("invalid name is rejected", func(t *testing.T) {
		_, err := parseEntityNames("ExampleEntity, second-entity")
		assert.ErrorContains(t, err, `invalid entity name "second-entity"`)
	})

	t.Run("names that only differ in case are rejected", func(t *testing.T) {
		_, err := parseEntityNames("SalesID, SalesId")
		assert.ErrorContains(t, err, "only differ in case")
	})
}

func TestValidateFlagRelations(t *testing.T) {
	t.Run("non-interactive mode with missing flag", func(t *testing.T) {
		err := validateFlagRelations(map[string]bool{
			NameFlagName: false,
			TypeFlagName: true,
		}, false, false)

		require.Error(t, err)
		assert.ErrorContains(t, err, "--name")
	})

	t.Run("non-interactive mode with store enabled and vendor missing", func(t *testing.T) {
		err := validateFlagRelations(map[string]bool{
			NameFlagName:  true,
			TypeFlagName:  true,
			StoreFlagName: true,
		}, true, false)

		require.Error(t, err)
		assert.ErrorContains(t, err, "--vendor")
	})

	t.Run("non-interactive mode with all required flags", func(t *testing.T) {
		require.NoError(t, validateFlagRelations(map[string]bool{
			NameFlagName:   true,
			TypeFlagName:   true,
			StoreFlagName:  true,
			VendorFlagName: true,
		}, true, false))
	})

	t.Run("interactive mode does not require any flag", func(t *testing.T) {
		require.NoError(t, validateFlagRelations(map[string]bool{}, true, true))
	})
}
