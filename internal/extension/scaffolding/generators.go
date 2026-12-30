package scaffolding

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	servicesPath   = "src/Resources/config/services.php"
	routesPath     = "src/Resources/config/routes.php"
	adminSrcPath   = "src/Resources/app/administration/src/"
	storefrontPath = "src/Resources/app/storefront/src/"
	viewsPath      = "src/Resources/views/storefront/"
	// mysqlMaxIdentifierLength is the longest table name MySQL and MariaDB accept.
	mysqlMaxIdentifierLength = 64
)

// Shopware loads services and routes of a plugin from these two files. Both are
// a PHP closure, so a generator adds its block in front of the closing "};".
const (
	servicesIntro = `<?php declare(strict_types=1);

use Symfony\Component\DependencyInjection\Loader\Configurator\ContainerConfigurator;

use function Symfony\Component\DependencyInjection\Loader\Configurator\service;

return static function (ContainerConfigurator $containerConfigurator): void {
    $services = $containerConfigurator->services();
`

	routesIntro = `<?php declare(strict_types=1);

use Symfony\Component\Routing\Loader\Configurator\RoutingConfigurator;

return static function (RoutingConfigurator $routes): void {
`

	configOutro = "};\n"
)

var entityNameRegexp = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// reservedEntityName would turn the generated definition and collection into
// EntityDefinition and EntityCollection, the framework classes they extend.
const reservedEntityName = "Entity"

// ValidateEntityName checks a single name passed to a generator that takes
// entities. PHP compares class names without case, so does this check.
func ValidateEntityName(entity string) error {
	if !entityNameRegexp.MatchString(entity) {
		return fmt.Errorf("invalid entity name %q: use PascalCase, e.g. ExampleEntity", entity)
	}

	if strings.EqualFold(entity, reservedEntityName) {
		return fmt.Errorf("invalid entity name %q: it collides with the Shopware classes the generated code extends, use a more specific name", entity)
	}

	return nil
}

// ValidateEntityNames checks the names passed to a generator that takes
// entities. Names that only differ in case are rejected, their files overwrite
// each other on a case-insensitive filesystem.
func ValidateEntityNames(entities []string) error {
	seen := make(map[string]string, len(entities))

	for _, entity := range entities {
		if err := ValidateEntityName(entity); err != nil {
			return err
		}

		if first, ok := seen[strings.ToLower(entity)]; ok {
			if first == entity {
				return fmt.Errorf("duplicate entity name %q", entity)
			}

			return fmt.Errorf("entity names %q and %q only differ in case", first, entity)
		}

		seen[strings.ToLower(entity)] = entity
	}

	return nil
}

// ValidateEntityTables checks that the table of every entity fits the MySQL
// identifier limit. The table name starts with the plugin class.
func ValidateEntityTables(className string, entities []string) error {
	for _, entity := range entities {
		table := entityTableName(className, entity)
		if len(table) > mysqlMaxIdentifierLength {
			return fmt.Errorf("table name %q is %d characters; MySQL allows at most %d", table, len(table), mysqlMaxIdentifierLength)
		}
	}

	return nil
}

func entityTableName(className, entity string) string {
	return tableName(className) + "_" + tableName(entity)
}

// Generators returns every generator that can be run inside an existing plugin.
func Generators() []Generator {
	return []Generator{
		{
			Name:        "admin-module",
			Short:       "Create an example administration module",
			Title:       "Admin Module",
			Description: "A custom Administration module adds its own pages, routes and menu entry to the Shopware Administration. It is built with Vue.js components that ship with your plugin. Use one when your plugin needs its own management interface in the Administration.",
			build:       buildAdminModule,
		},
		{
			Name:        "command",
			Short:       "Create an example console command",
			Title:       "Custom Command",
			Description: "Shopware CLI commands are based on Symfony Console. This means that creating custom commands in Shopware plugins follows the standard Symfony approach.",
			build:       buildCommand,
		},
		{
			Name:        "custom-fieldset",
			Short:       "Create an example custom field set",
			Title:       "Custom Fieldset",
			Description: "Custom fields are additional data fields that extend existing Shopware entities without requiring a complete entity extension. Use them when you need to store simple, scalar values such as text, numbers, or selections; for entity relationships, use an entity extension instead.",
			build:       buildCustomFieldset,
		},
		{
			Name:        "entity",
			Short:       "Create an entity with definition, collection and migration",
			Title:       "Custom Entities",
			Description: "Custom entities allow a plugin to store structured data in their own database tables using Shopware's Data Abstraction Layer. Use it when your plugin needs a dedicated custom entity with repositories, fields, and relationships for managing complex data.",
			Args:        "ENTITY...",
			build:       buildEntity,
		},
		{
			Name:        "event-subscriber",
			Short:       "Create an example event subscriber",
			Title:       "Event Subscriber",
			Description: "An event subscriber is a class that defines methods for listening to one or more events in Shopware. Use one when your plugin needs to react to events already dispatched by Shopware, such as after an entity has been loaded or written.",
			build:       buildEventSubscriber,
		},
		{
			Name:        "javascript-plugin",
			Short:       "Create an example storefront JavaScript plugin",
			Title:       "Javascript Plugin",
			Description: "A custom Storefront JavaScript plugin is an ES6 class that extends Shopware's plugin base class and adds client-side functionality to the storefront. Use one when you need to implement custom interactions or behavior, such as reacting to user actions or DOM events.",
			build:       buildJavascriptPlugin,
		},
		{
			Name:        "plugin-config",
			Short:       "Create an example plugin configuration",
			Title:       "Plugin Config",
			Description: "A plugin config.xml file defines a settings form that Shopware shows in the Administration for your plugin. Use one when merchants should configure values such as API keys, feature toggles, or other options through the system config instead of hard-coding them.",
			build:       buildPluginConfig,
		},
		{
			Name:        "scheduled-task",
			Short:       "Create an example scheduled task",
			Title:       "Scheduled Task",
			Description: "Quite often one might want to run any type of code on a regular basis, e.g. to clean up very old entries every once in a while, automatically. Usually known as \"Cronjobs\", Shopware 6 supports a ScheduledTask for this.",
			build:       buildScheduledTask,
		},
		{
			Name:        "store-api-route",
			Short:       "Create an example store-api route",
			Title:       "Store API Route",
			Description: "A custom Store API route is an endpoint that exposes plugin-specific functionality or data through Shopware's Store API. Use one when a headless frontend or external client needs to access custom shop functionality via structured API requests.",
			build:       buildStoreAPIRoute,
		},
		{
			Name:        "storefront-controller",
			Short:       "Create an example storefront controller",
			Title:       "Storefront Controller",
			Description: "A custom Storefront controller is a class that handles requests for a defined URL route in the Shopware storefront. Use one when your plugin needs to provide custom pages, endpoints, or dynamic content that is not covered by Shopware's existing routes.",
			build:       buildStorefrontController,
		},
	}
}

func buildAdminModule(_ PluginInfo, _ []string) (output, error) {
	const moduleImport = `// Import admin module
import './module/swag-example';
`

	const listPath = adminSrcPath + "module/swag-example/page/swag-example-list/"

	return output{
		Files: []file{
			{Path: adminSrcPath + "module/swag-example/index.js", Stub: "stubs/add/admin_module.js", Raw: true},
			{Path: listPath + "index.js", Stub: "stubs/add/admin_component_index.js", Raw: true},
			{Path: listPath + "swag-example-list.html.twig", Stub: "stubs/add/admin_component_template.html.twig", Raw: true},
			{Path: listPath + "swag-example-list.scss", Stub: "stubs/add/admin_component_styling.scss", Raw: true},
			{Path: adminSrcPath + "snippet/en.json", Stub: "stubs/add/admin_snippet.json", Raw: true},
			{Path: adminSrcPath + "snippet/de.json", Stub: "stubs/add/admin_snippet.json", Raw: true},
		},
		// Shopware creates main.js instead of appending to it, which drops the
		// import as soon as the plugin already has an entry point. Appending
		// keeps the module reachable without touching the existing code.
		Snippets: []snippet{{Path: adminSrcPath + "main.js", Content: moduleImport}},
	}, nil
}

func buildCommand(plugin PluginInfo, _ []string) (output, error) {
	const service = `
    $services->set(\%s\Command\ExampleCommand::class)
        ->tag('console.command');
`

	return output{
		Files: []file{
			{Path: "src/Command/ExampleCommand.php", Stub: "stubs/add/command.php.tmpl", Data: plugin.data()},
		},
		Snippets: []snippet{servicesSnippet(fmt.Sprintf(service, plugin.Namespace))},
	}, nil
}

func buildCustomFieldset(_ PluginInfo, _ []string) (output, error) {
	return output{
		Files: []file{
			{Path: "src/Resources/config/custom-fields.xml", Stub: "stubs/add/custom_fields.xml", Raw: true},
		},
	}, nil
}

func buildEventSubscriber(plugin PluginInfo, _ []string) (output, error) {
	const service = `
    $services->set(\%s\Subscriber\MySubscriber::class)
        ->tag('kernel.event_subscriber');
`

	return output{
		Files: []file{
			{Path: "src/Subscriber/MySubscriber.php", Stub: "stubs/add/event_subscriber.php.tmpl", Data: plugin.data()},
		},
		Snippets: []snippet{servicesSnippet(fmt.Sprintf(service, plugin.Namespace))},
	}, nil
}

func buildJavascriptPlugin(_ PluginInfo, _ []string) (output, error) {
	const pluginRegistration = `// Import all necessary Storefront plugins
import ExamplePlugin from './example-plugin/example-plugin.plugin';

// Register your plugin via the existing PluginManager
const PluginManager = window.PluginManager;

PluginManager.register('ExamplePlugin', ExamplePlugin, '[data-example-plugin]');
`

	return output{
		Files: []file{
			{Path: storefrontPath + "example-plugin/example-plugin.plugin.js", Stub: "stubs/add/javascript_plugin.js", Raw: true},
			{Path: viewsPath + "page/content/index.html.twig", Stub: "stubs/add/javascript_plugin_template.html.twig", Raw: true},
		},
		Snippets: []snippet{{Path: storefrontPath + "main.js", Content: pluginRegistration}},
	}, nil
}

func buildPluginConfig(_ PluginInfo, _ []string) (output, error) {
	return output{
		Files: []file{
			{Path: "src/Resources/config/config.xml", Stub: "stubs/add/plugin_config.xml", Raw: true},
		},
	}, nil
}

func buildScheduledTask(plugin PluginInfo, _ []string) (output, error) {
	const service = `
    $services->set(\%[1]s\ScheduledTask\ExampleTask::class)
        ->tag('shopware.scheduled.task');
    $services->set(\%[1]s\ScheduledTask\ExampleTaskHandler::class)
        ->args([
            service('scheduled_task.repository'),
            service('logger'),
        ])
        ->tag('messenger.message_handler');
`

	return output{
		Files: []file{
			{Path: "src/ScheduledTask/ExampleTask.php", Stub: "stubs/add/scheduled_task.php.tmpl", Data: plugin.data()},
			{Path: "src/ScheduledTask/ExampleTaskHandler.php", Stub: "stubs/add/scheduled_task_handler.php.tmpl", Data: plugin.data()},
		},
		Snippets: []snippet{servicesSnippet(fmt.Sprintf(service, plugin.Namespace))},
	}, nil
}

func buildStoreAPIRoute(plugin PluginInfo, _ []string) (output, error) {
	const service = `
    $services->set(\%s\Core\Content\Example\SalesChannel\ExampleRoute::class)
        ->public()
        ->args([
            service('product.repository'),
        ]);
`

	const route = `
    $routes->import('../../Core/**/*Route.php', 'attribute');
`

	const salesChannelPath = "src/Core/Content/Example/SalesChannel/"

	return output{
		Files: []file{
			{Path: salesChannelPath + "AbstractExampleRoute.php", Stub: "stubs/add/store_api_abstract_route.php.tmpl", Data: plugin.data()},
			{Path: salesChannelPath + "ExampleRoute.php", Stub: "stubs/add/store_api_route.php.tmpl", Data: plugin.data()},
			{Path: salesChannelPath + "ExampleRouteResponse.php", Stub: "stubs/add/store_api_response.php.tmpl", Data: plugin.data()},
		},
		Snippets: []snippet{
			servicesSnippet(fmt.Sprintf(service, plugin.Namespace)),
			routesSnippet(route),
		},
	}, nil
}

func buildStorefrontController(plugin PluginInfo, _ []string) (output, error) {
	const service = `
    $services->set(\%s\Storefront\Controller\ExampleController::class)
        ->public()
        ->call('setContainer', [service('service_container')]);
`

	const route = `
    $routes->import('../../Storefront/Controller/**/*Controller.php', 'attribute');
`

	return output{
		Files: []file{
			{Path: "src/Storefront/Controller/ExampleController.php", Stub: "stubs/add/storefront_controller.php.tmpl", Data: plugin.data()},
			{Path: viewsPath + "page/example.html.twig", Stub: "stubs/add/storefront_template.html.twig", Raw: true},
		},
		Snippets: []snippet{
			servicesSnippet(fmt.Sprintf(service, plugin.Namespace)),
			routesSnippet(route),
		},
	}, nil
}

func buildEntity(plugin PluginInfo, entities []string) (output, error) {
	const service = `
    $services->set(\%s\Core\Content\%s\%sDefinition::class)
        ->tag('shopware.entity.definition', ['entity' => '%s']);
`

	// All migrations of one run share a timestamp; the entity name keeps the
	// class names unique.
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)

	if err := ValidateEntityNames(entities); err != nil {
		return output{}, err
	}

	if err := ValidateEntityTables(plugin.ClassName, entities); err != nil {
		return output{}, err
	}

	var out output

	for _, entity := range entities {
		data := templateData{
			Namespace:  plugin.Namespace,
			ClassName:  plugin.ClassName,
			EntityName: entity,
			TableName:  entityTableName(plugin.ClassName, entity),
			Timestamp:  timestamp,
		}

		contentPath := "src/Core/Content/" + entity + "/"

		migration, err := migrationFile(plugin.Dir, data)
		if err != nil {
			return output{}, err
		}

		out.Files = append(out.Files,
			file{Path: contentPath + entity + "Entity.php", Stub: "stubs/add/entity.php.tmpl", Data: data},
			file{Path: contentPath + entity + "Definition.php", Stub: "stubs/add/entity_definition.php.tmpl", Data: data},
			file{Path: contentPath + entity + "Collection.php", Stub: "stubs/add/entity_collection.php.tmpl", Data: data},
			migration,
		)

		out.Snippets = append(out.Snippets, servicesSnippet(
			fmt.Sprintf(service, plugin.Namespace, entity, entity, data.TableName),
		))
	}

	return out, nil
}

// migrationFile returns the migration that creates the entity table. The file
// name carries the creation timestamp, so an earlier migration for the same
// entity can only be found by a glob. When one exists, its path is reused and
// the migration is reported as skipped instead of being written a second time.
func migrationFile(pluginDir string, data templateData) (file, error) {
	f := file{
		Path: fmt.Sprintf("src/Migration/Migration%sCreate%sTable.php", data.Timestamp, data.EntityName),
		Stub: "stubs/add/entity_migration.php.tmpl",
		Data: data,
	}

	if pluginDir == "" {
		return f, nil
	}

	pattern := filepath.Join(pluginDir, "src", "Migration", "Migration*Create"+data.EntityName+"Table.php")

	existing, err := filepath.Glob(pattern)
	if err != nil {
		return file{}, fmt.Errorf("look for existing migrations: %w", err)
	}

	// The glob for "Foo" also finds the migration of an entity "CreateFoo", only
	// the timestamp may stand between "Migration" and "Create".
	name := regexp.MustCompile(`^Migration\d+Create` + regexp.QuoteMeta(data.EntityName) + `Table\.php$`)

	for _, path := range existing {
		if base := filepath.Base(path); name.MatchString(base) {
			f.Path = "src/Migration/" + base
			break
		}
	}

	return f, nil
}

func (p PluginInfo) data() templateData {
	return templateData{
		Namespace: p.Namespace,
		ClassName: p.ClassName,
		TaskName:  tableName(p.ClassName) + ".example_task",
	}
}

func servicesSnippet(content string) snippet {
	return snippet{Path: servicesPath, Content: content, Intro: servicesIntro, Outro: configOutro}
}

func routesSnippet(content string) snippet {
	return snippet{Path: routesPath, Content: content, Intro: routesIntro, Outro: configOutro}
}

// tableName turns a PascalCase name into snake_case for tables and task names.
func tableName(name string) string {
	return strings.ToLower(strings.Join(splitPascalCase(name), "_"))
}

// Maps available generators by their title for easy lookup and returns the map.
func GeneratorsByTitle() map[string]Generator {
	generatorsByTitle := make(map[string]Generator)
	for _, generator := range Generators() {
		generatorsByTitle[generator.Title] = generator
	}
	return generatorsByTitle
}
