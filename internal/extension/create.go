package extension

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/shopware/shopware-cli/internal/extension/scaffolding"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/logging"
)

type ExtensionType string

const (
	Plugin ExtensionType = "plugin"
	Theme  ExtensionType = "theme"
)

// CreateOptions contains the choices used to create extension scaffolding.
type CreateOptions struct {
	Name   string
	Vendor string
	Type   ExtensionType
	Store  bool
	// Generators are the titles of the scaffolding options to run.
	Generators []string
	// Entities are the names passed to the generators that take entities.
	Entities []string
}

type ExtensionInfo struct {
	Options       CreateOptions
	ProjectDir    string
	TechnicalName string
	ExtensionDir  string
}

// Create writes extension scaffolding in the closest Shopware project.
func Create(ctx context.Context, opts CreateOptions) (err error) {
	logger := logging.FromContext(ctx)

	logger.Info("Creating extension...")

	var createBaseFiles func(string, string, string) error
	switch opts.Type {
	case Plugin:
		createBaseFiles = scaffolding.CreatePluginFiles
	case Theme:
		createBaseFiles = scaffolding.CreateThemeFiles
	default:
		return fmt.Errorf("unsupported extension type %q", opts.Type)
	}

	generators, err := plannedGenerators(opts)
	if err != nil {
		return err
	}

	projectDir, err := shop.FindClosestShopwareProject(false)
	if err != nil {
		return err
	}

	// The generators write the same code as "extension add", so the project has
	// to be new enough to understand it.
	if len(generators) > 0 {
		if err = ensureAddSupported(projectDir); err != nil {
			return err
		}
	}

	technicalName := deriveTechnicalName(opts.Name, opts.Vendor)
	extensionDir := deriveExtensionDirectoryName(projectDir, opts.Store, technicalName)

	err = scaffolding.CreateExtensionDir(extensionDir)
	if err != nil {
		return err
	}

	// Remove only the directory created above if a later step fails.
	defer func() {
		if err == nil {
			return
		}
		logger.Debugf("Rollback of %s", extensionDir)
		if cleanupErr := scaffolding.RemoveCreatedExtensionDir(extensionDir); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("rollback failed: %w", cleanupErr))
		}
	}()

	if err = createBaseFiles(extensionDir, opts.Name, opts.Vendor); err != nil {
		return fmt.Errorf("create extension files: %w", err)
	}

	pluginInfo := scaffolding.PluginInfo{
		Dir:       extensionDir,
		Namespace: scaffolding.DeriveNamespace(opts.Vendor, opts.Name),
		ClassName: scaffolding.DeriveClassName(opts.Vendor, opts.Name),
	}

	// Run the selected generators for the plugin.
	for _, planned := range generators {
		result, err := planned.generator.Run(pluginInfo, planned.args)
		if err != nil {
			return fmt.Errorf("run generator %q: %w", planned.generator.Title, err)
		}

		// result.Created, result.Updated and result.Skipped contain the paths.
		_ = result
	}

	logger.Infof("✓ Extension successfully created in %s", extensionDir)

	if opts.Type == Plugin && system.IsInteractionEnabled(ctx) {
		logger.Info(`Add features with "shopware-cli extension add" inside the extension directory`)
	}

	return nil
}

// plannedGenerator is a selected generator together with the arguments it runs
// with.
type plannedGenerator struct {
	generator scaffolding.Generator
	args      []string
}

// plannedGenerators resolves the selected titles and their arguments, so an
// unsupported selection fails before the first file is written.
func plannedGenerators(opts CreateOptions) ([]plannedGenerator, error) {
	if len(opts.Generators) == 0 {
		return nil, nil
	}

	if opts.Type != Plugin {
		return nil, fmt.Errorf("cannot use scaffolding options with extension type %q, they are only supported for plugins", opts.Type)
	}

	generatorsByTitle := scaffolding.GeneratorsByTitle()
	planned := make([]plannedGenerator, 0, len(opts.Generators))

	for _, title := range opts.Generators {
		generator, ok := generatorsByTitle[title]
		if !ok {
			return nil, fmt.Errorf("unknown generator %q", title)
		}

		var args []string
		if generator.Args != "" {
			if len(opts.Entities) == 0 {
				return nil, fmt.Errorf("cannot run %q without an entity name", title)
			}

			for _, entity := range opts.Entities {
				if err := scaffolding.ValidateEntityName(entity); err != nil {
					return nil, err
				}
			}

			args = opts.Entities
		}

		planned = append(planned, plannedGenerator{generator: generator, args: args})
	}

	return planned, nil
}

func deriveTechnicalName(name, vendor string) string {
	if vendor == "" {
		return name
	}
	return vendor + name
}

func deriveExtensionDirectoryName(projectDir string, store bool, technicalName string) string {
	pluginDir := "static-plugins"
	if store {
		pluginDir = "plugins"
	}

	return filepath.Join(projectDir, "custom", pluginDir, technicalName)
}

/**
Todos:
- ask for entity name and fields
- check shopware version in create workflow
- remove add command?
- add a summary and confirmation step
- better naming for generatros "name" and "title" variables
*/
