package shop

import (
	"context"
	"fmt"

	"github.com/shopware/shopware-cli/logging"
)

// ToolPHPVersion returns the PHP version the project configures for its QA
// tools. The project's php_version wins over the Docker setup's PHP version,
// as it does for the project's own image. An empty version means none is
// configured.
func (c *Config) ToolPHPVersion() string {
	if c.PHPVersion != "" {
		return c.PHPVersion
	}

	if c.Docker != nil && c.Docker.PHP != nil {
		return c.Docker.PHP.Version
	}

	return ""
}

// ContainerSettings are the settings of a project that decide whether and
// how a command runs in a container.
type ContainerSettings struct {
	// EnvironmentType is the type of the selected environment. It is empty
	// when the environment does not exist.
	EnvironmentType string
	// PinnedRuntime is the container engine the project pins. Empty leaves
	// the choice to the machine.
	PinnedRuntime string
	// PHPVersion is the PHP version of the project's tools. Empty means none
	// is configured.
	PHPVersion string
}

// ReadContainerSettings reads the container settings of the project for the
// environment. It logs nothing, because the command that runs afterwards
// reads the config again. With an unreadable config the settings are empty.
// With an unsupported PHP version only that version is missing.
func ReadContainerSettings(ctx context.Context, projectPath, configPath, environment string) (ContainerSettings, error) {
	quiet := logging.DisableLogger(ctx)

	cfg, err := ReadConfig(quiet, SearchConfigPath(quiet, projectPath, configPath), true)
	if err != nil {
		return ContainerSettings{}, err
	}

	var settings ContainerSettings

	if cfg.Container != nil {
		settings.PinnedRuntime = cfg.Container.Runtime
	}

	if resolved, err := cfg.ResolveEnvironment(environment); err == nil {
		settings.EnvironmentType = resolved.Type
	}

	phpVersion := cfg.ToolPHPVersion()
	if phpVersion == "" {
		return settings, nil
	}

	if err := ValidatePHPVersion(phpVersion); err != nil {
		return settings, fmt.Errorf("cannot select the CLI image: %w", err)
	}

	settings.PHPVersion = phpVersion

	return settings, nil
}
