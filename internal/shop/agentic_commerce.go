package shop

import "github.com/shyim/go-version"

const (
	AgenticCommercePackage = "shopware/agentic-commerce"
	// v1.0.0 declares no shopware/core constraint, so Composer could pick it
	// for a core the plugin does not support.
	agenticCommercePackageConstraint = ">=1.1.1"
	agenticCommerceInstallScript     = "bin/console sales-channel:file:enable --all"
)

// agenticCommerceConstraint starts at the first core release with the
// sales-channel:file:enable command; the install hook fails on older releases.
// It ends where the plugin's shopware/core constraint ends.
var agenticCommerceConstraint = version.MustConstraints(version.NewConstraint("~6.7.17"))

// SupportsAgenticCommerce reports whether a new project on the given Shopware
// version gets the Agentic Commerce plugin and its install hook. Dev branch
// names (e.g. dev-trunk) are not parseable and report false.
func SupportsAgenticCommerce(rawVersion string) bool {
	v, err := version.NewVersion(rawVersion)
	if err != nil {
		return false
	}

	return agenticCommerceConstraint.Check(v)
}

// EnableAgenticCommerceOnInstall makes the first installation switch on the
// AI discoverability files for all sales channels.
func (c *Config) EnableAgenticCommerceOnInstall() {
	if c.ConfigDeployment == nil {
		c.ConfigDeployment = &ConfigDeployment{}
	}

	c.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps = append(
		c.ConfigDeployment.Hooks.PostExtensionOnProjectInstall.Steps,
		ConfigDeploymentHookStep{Script: agenticCommerceInstallScript},
	)
}
