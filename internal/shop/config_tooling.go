package shop

import (
	"context"
	"path/filepath"

	"github.com/shopware/shopware-cli/internal/orchestration"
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

// ReadContainerSettings reads the container settings of the project for the
// environment. It logs nothing and reports no problem of the config, because
// the command that runs afterwards reads the config again. With an unreadable
// config the settings are empty. An environment that does not exist leaves
// the environment type empty.
func ReadContainerSettings(
	ctx context.Context,
	projectPath, configPath, environment string,
) orchestration.ProjectSettings {
	quiet := logging.DisableLogger(ctx)

	cfg, err := ReadConfig(quiet, SearchConfigPath(quiet, projectPath, configPath), true)
	if err != nil {
		return orchestration.ProjectSettings{}
	}

	settings := orchestration.ProjectSettings{PHPVersion: cfg.ToolPHPVersion()}

	if cfg.Container != nil {
		settings.PinnedRuntime = cfg.Container.Runtime
	}

	if cfg.Docker != nil {
		settings.AdditionalMounts = additionalMounts(projectPath, cfg.Docker.AdditionalMounts)
	}

	if resolved, err := cfg.ResolveEnvironment(environment); err == nil {
		settings.EnvironmentType = resolved.Type
	}

	return settings
}

// additionalMounts returns the configured paths as absolute paths. A relative
// path starts at the project directory.
func additionalMounts(projectPath string, configured []string) []string {
	var paths []string

	for _, path := range configured {
		if !filepath.IsAbs(path) {
			path = filepath.Join(projectPath, path)
		}

		paths = append(paths, filepath.Clean(path))
	}

	return paths
}
