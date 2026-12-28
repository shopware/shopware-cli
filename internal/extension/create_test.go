package extension

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/system"
)

func TestDeriveTechnicalName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "MyExtension", deriveTechnicalName("MyExtension", ""))
	assert.Equal(t, "MyVendorMyExtension", deriveTechnicalName("MyExtension", "MyVendor"))
}
func TestDeriveExtensionDirectoryName(t *testing.T) {
	projectDir := newProject(t)

	path := filepath.Join(projectDir, "custom", "static-plugins", "MyExtension")
	pathStore := filepath.Join(projectDir, "custom", "plugins", "MyVendorMyExtension")

	assert.Equal(t, path, deriveExtensionDirectoryName(projectDir, false, "MyExtension"))
	assert.Equal(t, pathStore, deriveExtensionDirectoryName(projectDir, true, "MyVendorMyExtension"))
}

func TestValidateExtensionName(t *testing.T) {
	t.Parallel()

	for _, valid := range []string{"SwagBasicExample", "MyPlugin", "AcmePayPal", "Swag2Example", "Example"} {
		assert.NoError(t, ValidateName(valid), valid)
	}

	for _, invalid := range []string{
		"", "swagBasicExample", "my-plugin", "My_Plugin",
		"My Plugin", "1Plugin", "Swag.Example",
	} {
		assert.Error(t, ValidateName(invalid), invalid)
	}
}

func TestValidateVendorName(t *testing.T) {
	t.Parallel()

	for _, valid := range []string{"Vendor", "MyVendor", "VendorAG"} {
		assert.NoError(t, ValidateVendor(valid), valid)
	}

	for _, invalid := range []string{
		"", "vendor", "my-vendor", "My_Vendor",
		"My Vendor", "1Vendor", "Vendor.Example",
	} {
		assert.Error(t, ValidateVendor(invalid), invalid)
	}
}

func TestValidateExtensionType(t *testing.T) {
	t.Parallel()

	for _, valid := range []ExtensionType{Plugin, Theme} {
		assert.NoError(t, ValidateType(valid), valid)
	}

	for _, invalid := range []ExtensionType{"", "pluginx", "themey", "invalid"} {
		assert.Error(t, ValidateType(invalid), invalid)
	}
}

func TestCreateErrors(t *testing.T) {
	t.Run("unsupported extension type", func(t *testing.T) {
		opts := validCreateOptions()
		opts.Type = "not-a-type"

		assert.EqualError(t, Create(t.Context(), opts), `unsupported extension type "not-a-type"`)
	})

	t.Run("generators selected for a theme", func(t *testing.T) {
		projectDir := newProject(t)
		opts := validCreateOptions()
		opts.Type = Theme
		opts.Generators = []string{"Custom Fieldset"}
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))

		assert.EqualError(t, Create(t.Context(), opts), `cannot use scaffolding options with extension type "theme", they are only supported for plugins`)
		assert.NoDirExists(t, extensionDir)
	})

	t.Run("entity generator without an entity name", func(t *testing.T) {
		projectDir := newProject(t)
		opts := validCreateOptions()
		opts.Generators = []string{"Custom Entities"}
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))

		assert.EqualError(t, Create(t.Context(), opts), `cannot run "Custom Entities" without an entity name`)
		assert.NoDirExists(t, extensionDir)
	})

	t.Run("entity generator with an invalid entity name", func(t *testing.T) {
		projectDir := newProject(t)
		opts := validCreateOptions()
		opts.Generators = []string{"Custom Entities"}
		opts.Entities = []string{"example entity"}
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))

		assert.ErrorContains(t, Create(t.Context(), opts), `invalid entity name "example entity"`)
		assert.NoDirExists(t, extensionDir)
	})

	t.Run("generators in a project below the version floor", func(t *testing.T) {
		projectDir := newProject(t)
		writeCoreLock(t, projectDir, "6.7.12.1")
		opts := validCreateOptions()
		opts.Generators = []string{"Custom Fieldset"}
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))

		err := Create(t.Context(), opts)

		assert.ErrorContains(t, err, "plugin generators require Shopware >="+MinimumAddShopwareVersion)
		assert.NoDirExists(t, extensionDir)
	})

	t.Run("generators in a project without a Shopware version", func(t *testing.T) {
		newProject(t)
		opts := validCreateOptions()
		opts.Generators = []string{"Custom Fieldset"}

		assert.ErrorContains(t, Create(t.Context(), opts), "cannot determine the Shopware version")
	})

	t.Run("unknown generator", func(t *testing.T) {
		opts := validCreateOptions()
		opts.Generators = []string{"Does Not Exist"}

		assert.EqualError(t, Create(t.Context(), opts), `unknown generator "Does Not Exist"`)
	})

	t.Run("cannot find Shopware project", func(t *testing.T) {
		t.Setenv("PROJECT_ROOT", "")
		t.Chdir(t.TempDir())

		err := Create(system.WithInteraction(t.Context(), false), validCreateOptions())

		assert.ErrorContains(t, err, "cannot find Shopware project")
	})

	t.Run("extension directory already exists", func(t *testing.T) {
		projectDir := newProject(t)
		opts := validCreateOptions()
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))
		require.NoError(t, os.Mkdir(extensionDir, 0o755))

		assert.ErrorContains(t, Create(t.Context(), opts), "already exists")
	})

	t.Run("path exists as file", func(t *testing.T) {
		projectDir := newProject(t)
		opts := validCreateOptions()
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))
		require.NoError(t, os.WriteFile(extensionDir, nil, 0o644))

		assert.ErrorContains(t, Create(t.Context(), opts), "not a directory")
	})

	t.Run("plugin root does not exist", func(t *testing.T) {
		projectDir := newProject(t)
		opts := validCreateOptions()
		require.NoError(t, os.RemoveAll(filepath.Join(projectDir, "custom")))
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))

		assert.ErrorContains(t, Create(t.Context(), opts), "does not exist")
		assert.NoDirExists(t, extensionDir)
	})

	t.Run("parent path not a directory", func(t *testing.T) {
		projectDir := newProject(t)
		opts := validCreateOptions()
		parentPath := filepath.Join(projectDir, "custom", "static-plugins")
		require.NoError(t, os.RemoveAll(parentPath))
		require.NoError(t, os.WriteFile(parentPath, nil, 0o644))
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))

		assert.ErrorContains(t, Create(t.Context(), opts), "not a directory")
		assert.NoDirExists(t, extensionDir)
	})

	t.Run("extension files cannot be written", func(t *testing.T) {
		projectDir := newProject(t)
		opts := validCreateOptions()
		opts.Vendor = "V"
		// Directory name stays under NAME_MAX (255); the plugin class file does not.
		opts.Name = strings.Repeat("A", 251)
		extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))

		assert.ErrorContains(t, Create(t.Context(), opts), "create extension files:")
		assert.NoDirExists(t, extensionDir)
	})
}

func TestCreateGeneratesAnExtension(t *testing.T) {
	for _, extensionType := range []ExtensionType{Plugin, Theme} {
		for _, store := range []bool{false, true} {
			t.Run(fmt.Sprintf("type=%s/store=%t", extensionType, store), func(t *testing.T) {
				projectDir := newProject(t)
				opts := validCreateOptions()
				opts.Type = extensionType
				opts.Store = store

				require.NoError(t, Create(t.Context(), opts))

				technicalName := deriveTechnicalName(opts.Name, opts.Vendor)
				extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, technicalName)
				assert.FileExists(t, filepath.Join(extensionDir, "composer.json"))
				assert.FileExists(t, filepath.Join(extensionDir, "src", technicalName+".php"))

				if extensionType == Plugin {
					assert.FileExists(t, filepath.Join(extensionDir, ".gitignore"))
					assert.FileExists(t, filepath.Join(extensionDir, "phpunit.xml"))
					assert.FileExists(t, filepath.Join(extensionDir, "tests", "TestBootstrap.php"))
					assert.NoFileExists(t, filepath.Join(extensionDir, "src", "Resources", "theme.json"))
					return
				}

				assert.FileExists(t, filepath.Join(extensionDir, "src", "Resources", "theme.json"))
				assert.FileExists(t, filepath.Join(
					extensionDir,
					"src/Resources/app/storefront/src/scss/overrides.scss",
				))
				assert.NoFileExists(t, filepath.Join(extensionDir, "phpunit.xml"))
			})
		}
	}
}

func TestCreateRunsSelectedGenerators(t *testing.T) {
	projectDir := newProject(t)
	writeCoreLock(t, projectDir, MinimumAddShopwareVersion)
	opts := validCreateOptions()
	opts.Generators = []string{"Custom Command", "Custom Entities"}
	opts.Entities = []string{"ExampleEntity", "SecondEntity"}

	require.NoError(t, Create(t.Context(), opts))

	extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, deriveTechnicalName(opts.Name, opts.Vendor))
	assert.FileExists(t, filepath.Join(extensionDir, "src", "Command", "ExampleCommand.php"))

	for _, entity := range opts.Entities {
		contentDir := filepath.Join(extensionDir, "src", "Core", "Content", entity)
		assert.FileExists(t, filepath.Join(contentDir, entity+"Entity.php"))
		assert.FileExists(t, filepath.Join(contentDir, entity+"Definition.php"))
		assert.FileExists(t, filepath.Join(contentDir, entity+"Collection.php"))

		migrations, err := filepath.Glob(filepath.Join(extensionDir, "src", "Migration", "Migration*Create"+entity+"Table.php"))
		require.NoError(t, err)
		assert.Len(t, migrations, 1)
	}
}

func validCreateOptions() CreateOptions {
	return CreateOptions{
		Name:   "MyExtension",
		Vendor: "MyVendor",
		Type:   Plugin,
	}
}

func newProject(t *testing.T) string {
	t.Helper()

	projectDir := t.TempDir()
	t.Setenv("PROJECT_ROOT", projectDir)
	require.NoError(t, os.MkdirAll(filepath.Join(projectDir, "custom", "plugins"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(projectDir, "custom", "static-plugins"), 0o755))
	return projectDir
}
