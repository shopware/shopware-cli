package scaffolding

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every generator has to render its stubs and may only create files on the
// first run.
func TestGeneratorsCreateFilesOnceRunInAPlugin(t *testing.T) {
	for _, generator := range Generators() {
		t.Run(generator.Name, func(t *testing.T) {
			plugin := newPlugin(t)

			var args []string
			if generator.Args != "" {
				args = []string{"ExampleEntity"}
			}

			result, err := generator.Run(plugin, args)
			require.NoError(t, err)
			assert.NotEmpty(t, result.Created)

			for _, path := range result.Created {
				assert.FileExists(t, filepath.Join(plugin.Dir, filepath.FromSlash(path)))
			}

			second, err := generator.Run(plugin, args)
			require.NoError(t, err)
			assert.Empty(t, second.Created)
			assert.Empty(t, second.Updated)
		})
	}
}

func TestAdminModuleGeneratorCreatesTheExampleComponent(t *testing.T) {
	plugin := newPlugin(t)

	result, err := generatorByName(t, "admin-module").Run(plugin, nil)
	require.NoError(t, err)

	listPath := adminSrcPath + "module/swag-example/page/swag-example-list/"
	assert.Subset(t, result.Created, []string{
		adminSrcPath + "module/swag-example/index.js",
		listPath + "index.js",
		listPath + "swag-example-list.html.twig",
		listPath + "swag-example-list.scss",
	})

	// The Twig stub is copied verbatim, its {{ }} are no Go template actions.
	assert.Contains(t, readPluginFile(t, plugin, listPath+"swag-example-list.html.twig"), "{{ $t('swag-example.general.list.cardText') }}")
	module := readPluginFile(t, plugin, adminSrcPath+"module/swag-example/index.js")
	assert.Contains(t, module, "import './page/swag-example-list';")
	assert.Contains(t, module, "swag-example.general.descriptionTextModule")
}

func TestScheduledTaskGeneratorRegistersTaskAndHandler(t *testing.T) {
	plugin := newPlugin(t)

	result, err := generatorByName(t, "scheduled-task").Run(plugin, nil)
	require.NoError(t, err)

	assert.Subset(t, result.Created, []string{
		"src/ScheduledTask/ExampleTask.php",
		"src/ScheduledTask/ExampleTaskHandler.php",
	})

	task := readPluginFile(t, plugin, "src/ScheduledTask/ExampleTask.php")
	assert.Contains(t, task, "return 'my_vendor_my_extension.example_task';")

	handler := readPluginFile(t, plugin, "src/ScheduledTask/ExampleTaskHandler.php")
	assert.Contains(t, handler, `namespace MyVendor\MyExtension\ScheduledTask;`)
	assert.Contains(t, handler, "#[AsMessageHandler(handles: ExampleTask::class)]")

	services := readPluginFile(t, plugin, servicesPath)
	assert.Contains(t, services, `$services->set(\MyVendor\MyExtension\ScheduledTask\ExampleTask::class)`)
	assert.Contains(t, services, `$services->set(\MyVendor\MyExtension\ScheduledTask\ExampleTaskHandler::class)`)
	assert.Contains(t, services, "->tag('messenger.message_handler');")
}

func TestEntityGeneratorPrefixesTableNameWithPlugin(t *testing.T) {
	plugin := newPlugin(t)

	result, err := generatorByName(t, "entity").Run(plugin, []string{"ExampleEntity"})
	require.NoError(t, err)

	assert.Contains(t, result.Created, "src/Core/Content/ExampleEntity/ExampleEntityDefinition.php")
	definition := readPluginFile(t, plugin, "src/Core/Content/ExampleEntity/ExampleEntityDefinition.php")
	assert.Contains(t, definition, "ENTITY_NAME = 'my_vendor_my_extension_example_entity'")
}

func TestEntityGeneratorRejectsInvalidEntityName(t *testing.T) {
	plugin := newPlugin(t)

	_, err := generatorByName(t, "entity").Run(plugin, []string{"notPascal"})

	assert.ErrorContains(t, err, `invalid entity name "notPascal"`)
}

func TestValidateEntityNames(t *testing.T) {
	t.Parallel()

	require.NoError(t, ValidateEntityNames([]string{"ExampleEntity", "SecondEntity"}))

	assert.ErrorContains(t, ValidateEntityNames([]string{"ExampleEntity", "ExampleEntity"}), `duplicate entity name "ExampleEntity"`)
	assert.ErrorContains(t, ValidateEntityNames([]string{"SalesID", "SalesId"}), `"SalesID" and "SalesId" only differ in case`)

	for _, reserved := range []string{"Entity", "ENTITY", "EnTiTy"} {
		assert.ErrorContains(t, ValidateEntityName(reserved), "it collides with the Shopware classes")
	}
}

func TestEntityGeneratorRejectsCollidingEntityNames(t *testing.T) {
	plugin := newPlugin(t)

	_, err := generatorByName(t, "entity").Run(plugin, []string{"SalesID", "SalesId"})

	assert.ErrorContains(t, err, "only differ in case")
	assert.NoDirExists(t, filepath.Join(plugin.Dir, "src", "Core", "Content", "SalesID"))
}

func TestEntityGeneratorRejectsOversizedTableName(t *testing.T) {
	plugin := newPlugin(t)
	entity := "E" + strings.Repeat("x", 50)

	_, err := generatorByName(t, "entity").Run(plugin, []string{entity})

	assert.ErrorContains(t, err, "MySQL allows at most 64")
	assert.NoDirExists(t, filepath.Join(plugin.Dir, "src", "Core", "Content", entity))
}

func TestPluginConfigGeneratorCreatesTheConfigXML(t *testing.T) {
	plugin := newPlugin(t)

	result, err := generatorByName(t, "plugin-config").Run(plugin, nil)
	require.NoError(t, err)

	assert.Equal(t, []string{"src/Resources/config/config.xml"}, result.Created)
	assert.Contains(t, readPluginFile(t, plugin, "src/Resources/config/config.xml"), "<card>")
}

func TestGeneratorsAreAdditiveOnly(t *testing.T) {
	t.Parallel()

	var names []string
	for _, generator := range Generators() {
		names = append(names, generator.Name)
	}

	assert.ElementsMatch(t, []string{
		"admin-module",
		"command",
		"custom-fieldset",
		"entity",
		"event-subscriber",
		"javascript-plugin",
		"plugin-config",
		"scheduled-task",
		"store-api-route",
		"storefront-controller",
	}, names)
}

func TestEntityGeneratorPreservesExistingFilesAndMigration(t *testing.T) {
	plugin := newPlugin(t)
	entityFile := "src/Core/Content/ExampleEntity/ExampleEntityEntity.php"
	migration := "src/Migration/Migration111CreateExampleEntityTable.php"
	writePluginFile(t, plugin, entityFile, "<?php // user entity\n")
	writePluginFile(t, plugin, migration, "<?php // user migration\n")

	result, err := generatorByName(t, "entity").Run(plugin, []string{"ExampleEntity"})
	require.NoError(t, err)

	assert.Contains(t, result.Skipped, entityFile)
	assert.Contains(t, result.Skipped, migration)
	assert.Equal(t, "<?php // user entity\n", readPluginFile(t, plugin, entityFile))
	assert.Equal(t, "<?php // user migration\n", readPluginFile(t, plugin, migration))

	entries, err := os.ReadDir(filepath.Join(plugin.Dir, "src", "Migration"))
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Equal(t, "Migration111CreateExampleEntityTable.php", entries[0].Name())
}

func TestCommandGeneratorAppendsServicesOnce(t *testing.T) {
	plugin := newPlugin(t)
	writePluginFile(t, plugin, servicesPath, servicesIntro+`
    $services->set(\MyVendor\MyExtension\Existing\Service::class);
`+configOutro)

	result, err := generatorByName(t, "command").Run(plugin, nil)
	require.NoError(t, err)
	assert.Contains(t, result.Updated, servicesPath)

	services := readPluginFile(t, plugin, servicesPath)
	assert.Contains(t, services, `Existing\Service::class`)
	assert.Equal(t, 1, strings.Count(services, `Command\ExampleCommand::class`))

	second, err := generatorByName(t, "command").Run(plugin, nil)
	require.NoError(t, err)
	assert.Contains(t, second.Skipped, servicesPath)
	assert.Equal(t, 1, strings.Count(readPluginFile(t, plugin, servicesPath), `Command\ExampleCommand::class`))
}

func TestStorefrontControllerGeneratorAppendsRoutesOnce(t *testing.T) {
	plugin := newPlugin(t)
	writePluginFile(t, plugin, routesPath, routesIntro+`
    $routes->import('../../Existing/**/*.php', 'attribute');
`+configOutro)

	result, err := generatorByName(t, "storefront-controller").Run(plugin, nil)
	require.NoError(t, err)
	assert.Contains(t, result.Updated, routesPath)

	routes := readPluginFile(t, plugin, routesPath)
	assert.Contains(t, routes, "Existing/**/*.php")
	assert.Equal(t, 1, strings.Count(routes, "Storefront/Controller/**/*Controller.php"))

	second, err := generatorByName(t, "storefront-controller").Run(plugin, nil)
	require.NoError(t, err)
	assert.Contains(t, second.Skipped, routesPath)
	assert.Equal(t, 1, strings.Count(readPluginFile(t, plugin, routesPath), "Storefront/Controller/**/*Controller.php"))
}

func TestAdminModuleGeneratorAppendsExistingMainJS(t *testing.T) {
	plugin := newPlugin(t)
	mainPath := adminSrcPath + "main.js"
	writePluginFile(t, plugin, mainPath, "// user entry\n")

	result, err := generatorByName(t, "admin-module").Run(plugin, nil)
	require.NoError(t, err)
	assert.Contains(t, result.Updated, mainPath)

	main := readPluginFile(t, plugin, mainPath)
	assert.True(t, strings.HasPrefix(main, "// user entry"))
	assert.Contains(t, main, "import './module/swag-example'")
}

func TestJavascriptPluginGeneratorAppendsExistingMainJS(t *testing.T) {
	plugin := newPlugin(t)
	mainPath := storefrontPath + "main.js"
	writePluginFile(t, plugin, mainPath, "// user storefront entry\n")

	result, err := generatorByName(t, "javascript-plugin").Run(plugin, nil)
	require.NoError(t, err)
	assert.Contains(t, result.Updated, mainPath)

	main := readPluginFile(t, plugin, mainPath)
	assert.True(t, strings.HasPrefix(main, "// user storefront entry"))
	assert.Contains(t, main, "PluginManager.register('ExamplePlugin'")
}

func generatorByName(t *testing.T, name string) Generator {
	t.Helper()

	for _, generator := range Generators() {
		if generator.Name == name {
			return generator
		}
	}

	t.Fatalf("unknown generator %q", name)

	return Generator{}
}

func newPlugin(t *testing.T) PluginInfo {
	t.Helper()

	return PluginInfo{
		Dir:       t.TempDir(),
		Namespace: `MyVendor\MyExtension`,
		ClassName: "MyVendorMyExtension",
	}
}

func readPluginFile(t *testing.T, plugin PluginInfo, path string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(plugin.Dir, filepath.FromSlash(path)))
	require.NoError(t, err)

	return string(content)
}

func writePluginFile(t *testing.T, plugin PluginInfo, path, content string) {
	t.Helper()

	dest := filepath.Join(plugin.Dir, filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(dest), 0o755))
	require.NoError(t, os.WriteFile(dest, []byte(content), 0o644))
}
