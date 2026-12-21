package shop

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
