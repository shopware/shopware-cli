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
	Name       string
	Vendor     string
	Type       ExtensionType
	Store      bool
	Generators []string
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

	projectDir, err := shop.FindClosestShopwareProject(false)
	if err != nil {
		return err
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

	generatorsMap := scaffolding.GeneratorsByTitle()

	pluginInfo := scaffolding.PluginInfo{
		Dir:       extensionDir,
		Namespace: scaffolding.DeriveNamespace(opts.Vendor, opts.Name),
		ClassName: scaffolding.DeriveClassName(opts.Vendor, opts.Name),
	}

	// Run the selected generators for the plugin.
	for _, title := range opts.Generators {
		generator, ok := generatorsMap[title]
		if !ok {
			return fmt.Errorf("unknown generator %q", title)
		}

		result, err := generator.Run(pluginInfo, nil)
		if err != nil {
			return fmt.Errorf("run generator %q: %w", title, err)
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
- generators only for plugins
- ask for entity name and fields
- check shopware version in create workflow
- remove add command?
- add a summary and confirmation step
- better naming for generatros "name" and "title" variables
*/
