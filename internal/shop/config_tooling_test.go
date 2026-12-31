package shop

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestToolPHPVersion(t *testing.T) {
	dockerPHP := func(version string) *ConfigDocker {
		return &ConfigDocker{PHP: &ConfigDockerPHP{Version: version}}
	}

	for name, tc := range map[string]struct {
		config     Config
		phpVersion string
	}{
		"nothing configured":                   {config: Config{}},
		"project PHP version":                  {config: Config{PHPVersion: "8.2"}, phpVersion: "8.2"},
		"project PHP version wins":             {config: Config{PHPVersion: "8.2", Docker: dockerPHP("8.4")}, phpVersion: "8.2"},
		"Docker setup without PHP version":     {config: Config{PHPVersion: "8.2", Docker: dockerPHP("")}, phpVersion: "8.2"},
		"Docker setup without PHP settings":    {config: Config{PHPVersion: "8.2", Docker: &ConfigDocker{}}, phpVersion: "8.2"},
		"Docker PHP version without a project": {config: Config{Docker: dockerPHP("8.5")}, phpVersion: "8.5"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.phpVersion, tc.config.ToolPHPVersion())
		})
	}
}
