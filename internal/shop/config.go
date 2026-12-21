package shop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dario.cat/mergo"
	"github.com/invopop/jsonschema"
	orderedmap "github.com/pb33f/ordered-map/v2"
	"gopkg.in/yaml.v3"

	"github.com/shopware/shopware-cli/internal/compatibility"
	"github.com/shopware/shopware-cli/internal/deprecation"
	"github.com/shopware/shopware-cli/internal/docker"
	"github.com/shopware/shopware-cli/internal/mysqldump"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/logging"
)

type EnvironmentConfig struct {
	// Where commands for this environment run. With "docker", QA commands run in a container of the Shopware CLI image. Defaults to "local".
	Type string `yaml:"type" jsonschema:"enum=local,enum=docker,enum=ssh"`
	// Shop URL for this named environment
	URL string `yaml:"url,omitempty"`
	// Admin API credentials for this named environment
	AdminApi *ConfigAdminApi `yaml:"admin_api,omitempty"`
	// SSH target of this named environment (type "ssh"): a Shopware project on a remote host reachable over SSH. Commands run through a multiplexed SSH connection, and the database is tunneled through it automatically.
	SSH *EnvironmentSSHConfig `yaml:"ssh,omitempty"`
}

// EnvironmentSSHDeploymentHooks run on each host around release activation, including rollback.
// Scripts run with sh -eu in the deployment storage directory (parent of ssh.directory).
// Post also runs after a failed pre hook or switch, so it can restart stopped workers.
// Unchanged rollouts do not run hooks.
type EnvironmentSSHDeploymentHooks struct {
	// Maximum runtime per hook in seconds. Zero uses 300. Requires timeout with --kill-after support on the remote host; timed-out hooks receive TERM, then KILL after five seconds.
	TimeoutSeconds int      `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty" jsonschema:"minimum=0"`
	Pre            []string `yaml:"pre,omitempty" json:"pre,omitempty"`
	Post           []string `yaml:"post,omitempty" json:"post,omitempty"`
}

type EnvironmentSSHConfig struct {
	// Host-side commands around release activation.
	Hooks *EnvironmentSSHDeploymentHooks `yaml:"hooks,omitempty"`

	// SSH host name or IP address for a single target. Mutually exclusive with hosts.
	Host string `yaml:"host,omitempty"`
	// SSH user. Defaults to the user configured in ~/.ssh/config or the current user
	User string `yaml:"user,omitempty"`
	// Account that runs remote deployment commands via non-interactive sudo. Defaults to the SSH login user (`user`).
	BecomeUser string `yaml:"become_user,omitempty"`
	// PHP-FPM or web server account that needs access to SSH deployment runtime files. Uses POSIX ACLs on the target.
	HTTPUser string `yaml:"http_user,omitempty"`
	// SSH port. Defaults to 22
	Port int `yaml:"port,omitempty"`
	// Absolute path of the Shopware project root on the remote host. For deployments, this is the active release symlink (any name); its parent holds deployment storage and must be dedicated to this deployment. Required on the single target or inherited/overridden by each named host.
	Directory string `yaml:"directory,omitempty"`
	// Path to the SSH private key file. Defaults to the ssh agent or the default key files
	IdentityFile string `yaml:"identity_file,omitempty"`
	// PHP binary used for PHP and console commands on the remote host (e.g. "/usr/bin/php8.3"). Defaults to "php"
	PHPBinary string `yaml:"php_binary,omitempty"`
	// Additional arguments passed to the PHP binary for PHP and console commands on the remote host (e.g. ["-d", "memory_limit=512M"] or ["-c", "/path/to/php.ini"]). Appended after the binary.
	PHPArgs []string `yaml:"php_args,omitempty"`
	// Persistent files and directories linked into SSH deployment releases.
	Cachetool *EnvironmentSSHCachetoolConfig `yaml:"cachetool,omitempty"`
	Shared    *EnvironmentSSHSharedConfig    `yaml:"shared,omitempty"`
	// Named SSH targets, mutually exclusive with host. Persistent shared directories must be shared across hosts; releases, the active symlink and .shopware-cli remain host-local.
	Hosts map[string]*EnvironmentSSHHostConfig `yaml:"hosts,omitempty"`
	// Named host running migrations and initialization. Required with multiple hosts; defaults to the only host otherwise.
	MigrationHost string `yaml:"migration_host,omitempty"`
	// Maximum concurrent host operations. Zero uses the default of 2; the maximum is 32.
	Parallelism int `yaml:"parallelism,omitempty" jsonschema:"minimum=0,maximum=32"`
}

type Config struct {
	AdditionalConfigs []string `yaml:"include,omitempty"`
	// !append conditions collected from this file and its includes, resolved by ReadConfig
	pendingWhereAppend []tableCondition
	// Original project conditions, excluding local overrides and included values.
	sourceWhere    map[string]any
	hasSourceWhere bool
	// Shop URL. Prefer environments.local.url or another named environment; the top-level url key is used only when environments.local is absent.
	URL string `yaml:"url,omitempty" jsonschema:"deprecated=true"`
	// Controls date-based compatibility behavior, formatted as YYYY-MM-DD.
	CompatibilityDate string `yaml:"compatibility_date,omitempty" jsonschema:"format=date"`
	// PHP version (e.g. "8.3") used for local PHP and Composer commands of this project. Written by "project create" for non-Docker projects. The matching PHP is looked up on the machine running the command, so the value stays portable across machines; it takes precedence over the php found in PATH, while the PHP_BINARY environment variable overrides it. Also selects the Shopware CLI image for QA commands in a container.
	PHPVersion string       `yaml:"php_version,omitempty"`
	Build      *ConfigBuild `yaml:"build,omitempty"`
	// Admin API credentials. Prefer environments.local.admin_api or another named environment; the top-level admin_api key is used only when environments.local is absent.
	AdminApi         *ConfigAdminApi   `yaml:"admin_api,omitempty" jsonschema:"deprecated=true"`
	ConfigDump       *ConfigDump       `yaml:"dump,omitempty"`
	ConfigDeployment *ConfigDeployment `yaml:"deployment,omitempty"`
	Validation       *ConfigValidation `yaml:"validation,omitempty"`
	ImageProxy       *ConfigImageProxy `yaml:"image_proxy,omitempty"`
	// Docker dev environment configuration
	Docker *ConfigDocker `yaml:"docker,omitempty"`
	// Container settings for commands that run in a container
	Container *ConfigContainer `yaml:"container,omitempty"`
	// Named shop targets. Empty -e selects environments.local. Store url and admin_api here rather than at the top level.
	Environments map[string]*EnvironmentConfig `yaml:"environments,omitempty"`
	// When enabled, composer scripts will be disabled during CI builds
	DisableComposerScripts bool `yaml:"disable_composer_scripts,omitempty"`
	// When enabled, composer install will be skipped during CI builds
	DisableComposerInstall bool `yaml:"disable_composer_install,omitempty"`
	foundConfig            bool
	storageLocation        string
}

// ResolveEnvironment returns the named environment, or for an empty name
// environments.local with the deprecated top-level url/admin_api as fallback.
func (c *Config) ResolveEnvironment(name string) (*EnvironmentConfig, error) {
	if name != "" {
		env, ok := c.Environments[name]
		if !ok {
			if len(c.Environments) == 0 {
				return nil, fmt.Errorf("environment %q not found in config, no environments are configured", name)
			}

			return nil, fmt.Errorf("environment %q not found in config, available: %s", name, strings.Join(slices.Sorted(maps.Keys(c.Environments)), ", "))
		}
		if env == nil {
			return nil, fmt.Errorf("environment %q has no configuration", name)
		}
		return env, nil
	}

	local, ok := c.Environments["local"]
	if !ok || local == nil {
		return c.topLevelEnvironment(nil), nil
	}

	if !c.HasDeprecatedTopLevelShop() {
		return local, nil
	}

	return c.topLevelEnvironment(local), nil
}

// topLevelEnvironment builds the environment from the deprecated top-level
// url/admin_api, using values set on base where present.
func (c *Config) topLevelEnvironment(base *EnvironmentConfig) *EnvironmentConfig {
	env := EnvironmentConfig{Type: "local"}
	if base != nil {
		env = *base
		if env.Type == "" {
			env.Type = "local"
		}
	}

	if env.URL == "" {
		env.URL = c.URL
	}

	if env.AdminApi == nil {
		env.AdminApi = c.AdminApi
	}

	return &env
}

// EffectiveURL returns the URL of the default environment:
// environments.local.url, falling back to the deprecated top-level url.
func (c *Config) EffectiveURL() string {
	if c == nil {
		return ""
	}

	if env, ok := c.Environments["local"]; ok && env != nil && env.URL != "" {
		return env.URL
	}

	return c.URL
}

// HasDeprecatedTopLevelShop reports whether the config still stores a shop
// target at the top-level url or admin_api keys.
func (c *Config) HasDeprecatedTopLevelShop() bool {
	return c.URL != "" || c.AdminApi != nil
}

// SetLocalShop stores the shop URL and optional Admin API credentials on
// environments.local. It does not set top-level url or admin_api.
func (c *Config) SetLocalShop(url string, adminApi *ConfigAdminApi) {
	env := c.ensureLocalEnvironment()
	env.URL = url
	if adminApi != nil {
		env.AdminApi = adminApi
	}
}

func (c *Config) ensureLocalEnvironment() *EnvironmentConfig {
	if c.Environments == nil {
		c.Environments = make(map[string]*EnvironmentConfig)
	}
	if env := c.Environments["local"]; env != nil {
		return env
	}
	env := &EnvironmentConfig{Type: "local"}
	c.Environments["local"] = env
	return env
}

// WithEnvironment returns a copy of the config with URL and Admin API credentials from ResolveEnvironment, keeping base values the environment does not override.
func (c *Config) WithEnvironment(name string) (*Config, error) {
	env, err := c.ResolveEnvironment(name)
	if err != nil {
		return nil, err
	}

	cfg := *c

	if env.URL != "" {
		cfg.URL = env.URL
	}

	if env.AdminApi != nil {
		cfg.AdminApi = env.AdminApi
	}

	return &cfg, nil
}

// GetStorageLocation will return the actual file path where the config either was loaded from or will be persisted to.
func (c *Config) GetStorageLocation() string {
	if c.storageLocation == "" {
		// fallback to default recommended storage location
		return ".config/shopware-project.yml"
	}

	return c.storageLocation
}

// SetStorageLocation sets the file path WriteConfig persists the config to.
func (c *Config) SetStorageLocation(path string) {
	c.storageLocation = path
}

func (c *Config) IsAdminAPIConfigured() bool {
	if c.AdminApi == nil {
		return false
	}

	return (c.AdminApi.ClientId != "" && c.AdminApi.ClientSecret != "") || (c.AdminApi.Username != "" && c.AdminApi.Password != "")
}

func (c *Config) HasCompatibilityDate() bool {
	return c.CompatibilityDate != ""
}

func (c *Config) IsCompatibilityDateAtLeast(requiredDate string) (bool, error) {
	return compatibility.IsAtLeast(c.CompatibilityDate, requiredDate)
}

func (c *Config) IsCompatibilityDateBefore(requiredDate string) bool {
	return compatibility.IsBefore(c.CompatibilityDate, requiredDate)
}

type ConfigBuild struct {
	// When enabled, the assets will not be copied to the public folder
	DisableAssetCopy bool `yaml:"disable_asset_copy,omitempty"`
	// When enabled, the assets of extensions will be removed from the extension public folder. (Requires Shopware 6.5.2.0)
	RemoveExtensionAssets bool `yaml:"remove_extension_assets,omitempty"`
	// When enabled, the extensions source code will be keep in the final build
	KeepExtensionSource bool `yaml:"keep_extension_source,omitempty"`
	// When enabled, the source maps will not be removed from the final build
	KeepSourceMaps bool `yaml:"keep_source_maps,omitempty"`
	// Paths to delete for the final build
	CleanupPaths []string `yaml:"cleanup_paths,omitempty"`
	// Browserslist configuration for the Storefront build
	Browserslist string `yaml:"browserslist,omitempty"`
	// Extensions to exclude from the build
	ExcludeExtensions []string `yaml:"exclude_extensions,omitempty"`
	// When enabled, the storefront build will be skipped
	DisableStorefrontBuild bool `yaml:"disable_storefront_build,omitempty"`
	// When enabled, the checksum.json generation for extensions will be skipped
	DisableChecksums bool `yaml:"disable_checksums,omitempty"`
	// When enabled, an already existing checksum.json in an extension will be kept instead of being overwritten
	KeepExistingChecksums bool `yaml:"keep_existing_checksums,omitempty"`
	// Extensions to force build for, even if they have compiled files
	ForceExtensionBuild []ConfigBuildExtension `yaml:"force_extension_build,omitempty"`
	// When enabled, the shopware admin will be built
	ForceAdminBuild bool `yaml:"force_admin_build,omitempty"`
	// Keep following node_modules in the final build
	KeepNodeModules []string `yaml:"keep_node_modules,omitempty"`
	// MJML email template compilation configuration
	MJML *ConfigBuildMJML `yaml:"mjml,omitempty"`
	// When enabled, built assets are cached and restored on subsequent builds when sources haven't changed
	AssetCaching bool `yaml:"asset_caching,omitempty"`
	// Hooks to run at specific points during CI builds
	Hooks *ConfigBuildHooks `yaml:"hooks,omitempty"`
	// Shopware bundles to include in builds (alternative to composer.json extra.shopware-bundles)
	Bundles []ConfigProjectBundle `yaml:"bundles,omitempty"`
}

// ConfigProjectBundle defines a project-level Shopware bundle.
type ConfigProjectBundle struct {
	// Relative path from project root to the bundle directory
	Path string `yaml:"path" jsonschema:"required"`
	// Optional override for the bundle name; defaults to the directory basename
	Name string `yaml:"name,omitempty"`
}

// ConfigBuildHooks defines hooks to run at specific points during CI builds.
type ConfigBuildHooks struct {
	// Commands to run before anything runs
	Pre []string `yaml:"pre,omitempty"`
	// Commands to run after everything completes
	Post []string `yaml:"post,omitempty"`
	// Commands to run before composer install
	PreComposer []string `yaml:"pre-composer,omitempty"`
	// Commands to run after composer install
	PostComposer []string `yaml:"post-composer,omitempty"`
	// Commands to run before asset build
	PreAssets []string `yaml:"pre-assets,omitempty"`
	// Commands to run after asset build
	PostAssets []string `yaml:"post-assets,omitempty"`
}

func (c ConfigBuild) IsMjmlEnabled() bool {
	if c.MJML == nil {
		return false
	}

	return c.MJML.Enabled
}

// ConfigBuildExtension defines the configuration for forcing extension builds.
type ConfigBuildExtension struct {
	// Name of the extension
	Name string `yaml:"name" jsonschema:"required"`
}

// ConfigBuildMJML defines the configuration for MJML email template compilation.
type ConfigBuildMJML struct {
	// Whether to enable MJML compilation
	Enabled bool `yaml:"enabled,omitempty"`
	// Directories to search for MJML files
	SearchPaths []string `yaml:"search_paths,omitempty"`
	// When enabled, mj-include directives in MJML templates are processed.
	// MJML 5 ignores mj-include by default for security reasons; set this to
	// true to opt back in. Each search_path is automatically added to the
	// mj-include allowlist for files compiled inside it, so templates can
	// include siblings under the same search_path (e.g. a shared _includes/
	// folder) without further configuration.
	AllowIncludes bool `yaml:"allow_includes,omitempty"`
	// Extra directories outside any search_path that mj-include is allowed to
	// read from. Relative paths are resolved against the project root.
	// Absolute paths are used as-is. Most projects do not need this — set it
	// only when partials live outside the search_path tree. Implies
	// allow_includes.
	IncludePaths []string `yaml:"include_paths,omitempty"`
}

func (c ConfigBuildMJML) GetPaths(projectRoot string) []string {
	if len(c.SearchPaths) > 0 {
		absolutePaths := make([]string, len(c.SearchPaths))
		for i, path := range c.SearchPaths {
			if filepath.IsAbs(path) {
				absolutePaths[i] = path
			} else {
				absolutePaths[i] = filepath.Join(projectRoot, path)
			}
		}

		return absolutePaths
	}

	return []string{
		filepath.Join(projectRoot, "custom", "plugins"),
		filepath.Join(projectRoot, "custom", "static-plugins"),
	}
}

// ResolveIncludePaths returns IncludePaths as absolute paths. Relative entries
// are resolved against projectRoot; absolute entries are returned unchanged.
// Returns nil when no paths are configured.
func (c ConfigBuildMJML) ResolveIncludePaths(projectRoot string) []string {
	if len(c.IncludePaths) == 0 {
		return nil
	}

	resolved := make([]string, len(c.IncludePaths))
	for i, p := range c.IncludePaths {
		if filepath.IsAbs(p) {
			resolved[i] = p
		} else {
			resolved[i] = filepath.Join(projectRoot, p)
		}
	}
	return resolved
}

type ConfigAdminApi struct {
	// Client ID of integration
	ClientId string `yaml:"client_id,omitempty"`
	// Client Secret of integration
	ClientSecret string `yaml:"client_secret,omitempty"`
	// Username of admin user
	Username string `yaml:"username,omitempty"`
	// Password of admin user
	Password string `yaml:"password,omitempty"`
	// Disable SSL certificate check
	DisableSSLCheck bool `yaml:"disable_ssl_check,omitempty"`
}

type ConfigDump struct {
	// Exclude customer, order, newsletter, review, document, and related history data while keeping table schemas; includes clean mode
	SkipCustomerData bool `yaml:"skip_customer_data,omitempty"`
	// Additional tables to export with schema only when skipping customer data, supports glob wildcards (e.g. "payone_payment_*")
	SkipCustomerDataTables []string `yaml:"skip_customer_data_tables,omitempty"`
	// Allows to rewrite single columns, perfect for GDPR compliance
	Rewrite map[string]map[string]string `yaml:"rewrite,omitempty"`
	// Only export the schema of these tables, supports glob wildcards (e.g. "customer*")
	NoData []string `yaml:"nodata,omitempty"`
	// Ignore these tables from export, supports glob wildcards (e.g. "customer*")
	Ignore []string `yaml:"ignore,omitempty"`
	// Add an where condition to that table, schema is table name as key, and where statement as value
	// A value tagged with !append is combined with AND onto the condition of the same table instead of replacing the one from an included config, e.g. "system_config: !append \"configuration_key NOT LIKE 'my.%'\"" results in (included condition) AND (this condition)
	Where map[string]string `yaml:"where,omitempty"`
	// where conditions tagged with !append in this file
	whereAppend []tableCondition
	// Limit the amount of exported rows of a table, schema is table name as key. All tables referencing the limited table via foreign keys (also transitively) are filtered automatically, so they only contain rows belonging to the kept rows. A second limit on a table that is already filtered this way is rejected. When the limited table references itself (e.g. product.parent_id), the ancestors of the kept rows are exported too, so the dump stays importable. Requires the CREATE and DROP privileges to freeze the kept rows into staging tables
	Limit map[string]mysqldump.TableLimit `yaml:"limit,omitempty"`
}

// EnableClean adds default tables that should be excluded from data dump in clean mode
func (c *ConfigDump) EnableClean() {
	cleanTables := []string{
		"cart",
		"customer_recovery",
		"dead_message",
		"enqueue",
		"messenger_messages",
		"import_export_log",
		"increment",
		"elasticsearch_index_task",
		"log_entry",
		"message_queue_stats",
		"notification",
		"payment_token",
		"refresh_token",
		"version",
		"version_commit",
		"version_commit_data",
		"webhook_event_log",
		"webhook_delivery",
		"webhook_stream",
	}
	for _, table := range cleanTables {
		if !slices.Contains(c.NoData, table) {
			c.NoData = append(c.NoData, table)
		}
	}
}

// EnableAnonymization adds default column rewrites for anonymizing customer data
func (c *ConfigDump) EnableAnonymization() {
	if c.Rewrite == nil {
		c.Rewrite = make(map[string]map[string]string)
	}

	anonymizationRewrites := map[string]map[string]string{
		"customer": {
			"first_name":     "faker.Person.FirstName()",
			"last_name":      "faker.Person.LastName()",
			"company":        "faker.Person.Name()",
			"title":          "faker.Person.Name()",
			"email":          "faker.Internet.SafeEmail()",
			"remote_address": "faker.Internet.Ipv4()",
		},
		"customer_address": {
			"first_name":   "faker.Person.FirstName()",
			"last_name":    "faker.Person.LastName()",
			"company":      "faker.Person.Name()",
			"title":        "faker.Person.Name()",
			"street":       "faker.Address.StreetAddress()",
			"zipcode":      "faker.Address.PostCode()",
			"city":         "faker.Address.City()",
			"phone_number": "faker.Phone.Number()",
		},
		"log_entry": {
			"provider": "",
		},
		"newsletter_recipient": {
			"email":      "faker.Internet.SafeEmail()",
			"first_name": "faker.Person.FirstName()",
			"last_name":  "faker.Person.LastName()",
			"city":       "faker.Address.City()",
		},
		"order_address": {
			"first_name":   "faker.Person.FirstName()",
			"last_name":    "faker.Person.LastName()",
			"company":      "faker.Person.Name()",
			"title":        "faker.Person.Name()",
			"street":       "faker.Address.StreetAddress()",
			"zipcode":      "faker.Address.PostCode()",
			"city":         "faker.Address.City()",
			"phone_number": "faker.Phone.Number()",
		},
		"order_customer": {
			"first_name":     "faker.Person.FirstName()",
			"last_name":      "faker.Person.LastName()",
			"company":        "faker.Person.Name()",
			"title":          "faker.Person.Name()",
			"email":          "faker.Internet.SafeEmail()",
			"remote_address": "faker.Internet.Ipv4()",
		},
		"product_review": {
			"email": "faker.Internet.SafeEmail()",
		},
	}

	// Merge with existing rewrites; user-supplied values take precedence over defaults
	for table, columns := range anonymizationRewrites {
		if _, exists := c.Rewrite[table]; !exists {
			c.Rewrite[table] = columns
			continue
		}

		for column, rewrite := range columns {
			if _, columnExists := c.Rewrite[table][column]; !columnExists {
				c.Rewrite[table][column] = rewrite
			}
		}
	}
}

// NormalizeFakerExpressions wraps bare faker expressions with {{- -}} delimiters
// so they can be properly evaluated by the mysqldump faker processor.
func (c *ConfigDump) NormalizeFakerExpressions() {
	if c.Rewrite == nil {
		return
	}

	for table, columns := range c.Rewrite {
		for column, value := range columns {
			trimmed := strings.TrimSpace(value)
			if strings.HasPrefix(trimmed, "faker.") && !strings.Contains(value, "{{-") {
				c.Rewrite[table][column] = "{{- " + trimmed + " -}}"
			}
		}
	}
}

type ConfigDeployment struct {
	// Skip asset installation during deployment when assets were built in CI/CD. This can also be enabled with SHOPWARE_DEPLOYMENT_SKIP_ASSETS_INSTALL=1.
	SkipAssetsInstall *bool `yaml:"skip-assets-install,omitempty"`

	Hooks struct {
		// The pre hook will be executed before the deployment
		Pre ConfigDeploymentHook `yaml:"pre"`
		// The post hook will be executed after the deployment
		Post ConfigDeploymentHook `yaml:"post"`
		// The pre-install hook will be executed before the installation
		PreInstall ConfigDeploymentHook `yaml:"pre-install"`
		// The post-install hook will be executed after the installation
		PostInstall ConfigDeploymentHook `yaml:"post-install"`
		// The post-extension-on-project-install hook will be executed after project extensions are installed
		PostExtensionOnProjectInstall ConfigDeploymentHook `yaml:"post-extension-on-project-install"`
		// The pre-update hook will be executed before the update
		PreUpdate ConfigDeploymentHook `yaml:"pre-update"`
		// The post-update hook will be executed after the update
		PostUpdate ConfigDeploymentHook `yaml:"post-update"`
	} `yaml:"hooks"`

	Store struct {
		LicenseDomain string `yaml:"license-domain"`
	} `yaml:"store"`

	Cache struct {
		AlwaysClear bool `yaml:"always_clear"`
	} `yaml:"cache"`

	// The extension management of the deployment
	ExtensionManagement struct {
		// When enabled, the extensions will be installed, updated, and removed
		Enabled bool `yaml:"enabled"`
		// Which extensions should not be managed
		Exclude []string `yaml:"exclude"`

		Overrides ConfigDeploymentOverrides `yaml:"overrides"`

		// DEPRECATED, On these extensions, it will be always called plugin:update
		ForceUpdatesDeprecated []string `yaml:"force_updates,omitempty" jsonschema:"deprecated=true"`
		// On these extensions, it will be always called plugin:update
		ForceUpdate []string `yaml:"force-update,omitempty"`
	} `yaml:"extension-management"`

	OneTimeTasks []struct {
		Id     string `yaml:"id" jsonschema:"required"`
		Script string `yaml:"script" jsonschema:"required"`
	} `yaml:"one-time-tasks"`

	// Staging mode configuration for the deployment
	Staging *ConfigDeploymentStaging `yaml:"staging,omitempty"`

	// OpenSearch configuration for the deployment.
	OpenSearch *ConfigDeploymentOpenSearch `yaml:"opensearch,omitempty"`
}

// ConfigDeploymentStaging defines staging mode configuration.
type ConfigDeploymentStaging struct {
	// When enabled, staging setup commands will be executed during installation and upgrade
	Enabled bool `yaml:"enabled,omitempty"`
}

// ConfigDeploymentOpenSearch defines OpenSearch actions during deployment.
type ConfigDeploymentOpenSearch struct {
	// When enabled, OpenSearch indexes are created after a fresh installation.
	IndexOnInstall bool `yaml:"index-on-install,omitempty"`
}

// ConfigDeploymentHookStep is a single titled step of a deployment hook.
type ConfigDeploymentHookStep struct {
	// An optional title shown in the deployment output for this step
	Title string `yaml:"title,omitempty"`
	// The script that is executed for this step
	Script string `yaml:"script"`
}

// ConfigDeploymentHook is a deployment hook. It can either be a single script
// (string) or a list of steps that are executed individually. Each step can be
// a plain script string or an object with a "title" and a "script".
type ConfigDeploymentHook struct {
	Steps []ConfigDeploymentHookStep
}

// MarshalYAML preserves the public hook format when packaging resolved config.
// The internal Steps wrapper is not accepted by UnmarshalYAML.
func (h ConfigDeploymentHook) MarshalYAML() (any, error) {
	if len(h.Steps) == 0 {
		return "", nil
	}
	return h.Steps, nil
}

func (h *ConfigDeploymentHook) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		var script string
		if err := value.Decode(&script); err != nil {
			return err
		}

		h.Steps = nil
		if script != "" {
			h.Steps = []ConfigDeploymentHookStep{{Script: script}}
		}

		return nil
	}

	if value.Kind == yaml.SequenceNode {
		steps := make([]ConfigDeploymentHookStep, 0, len(value.Content))
		for _, node := range value.Content {
			if node.Kind == yaml.ScalarNode {
				var script string
				if err := node.Decode(&script); err != nil {
					return err
				}

				steps = append(steps, ConfigDeploymentHookStep{Script: script})

				continue
			}

			var step ConfigDeploymentHookStep
			if err := node.Decode(&step); err != nil {
				return err
			}

			steps = append(steps, step)
		}

		h.Steps = steps

		return nil
	}

	return errors.New("invalid hook: expected a script string or a list of steps")
}

func (ConfigDeploymentHook) JSONSchema() *jsonschema.Schema {
	stepProperties := orderedmap.New[string, *jsonschema.Schema]()
	stepProperties.Set("title", &jsonschema.Schema{
		Type:        "string",
		Description: "An optional title shown in the deployment output for this step",
	})
	stepProperties.Set("script", &jsonschema.Schema{
		Type:        "string",
		Description: "The script that is executed for this step",
	})

	step := &jsonschema.Schema{
		Type:                 "object",
		Properties:           stepProperties,
		Required:             []string{"script"},
		AdditionalProperties: jsonschema.FalseSchema,
	}

	return &jsonschema.Schema{
		Description: "Either a single script or a list of steps (a script string or a {title, script} object) executed individually",
		OneOf: []*jsonschema.Schema{
			{Type: "string"},
			{
				Type: "array",
				Items: &jsonschema.Schema{
					OneOf: []*jsonschema.Schema{
						{Type: "string"},
						step,
					},
				},
			},
		},
	}
}

type ConfigDeploymentOverrides map[string]struct {
	State string `yaml:"state"`
}

func (c ConfigDeploymentOverrides) JSONSchema() *jsonschema.Schema {
	properties := orderedmap.New[string, *jsonschema.Schema]()

	properties.Set("state", &jsonschema.Schema{
		Type: "string",
		Enum: []interface{}{"inactive", "remove", "ignore", "installed"},
	})

	properties.Set("keepUserData", &jsonschema.Schema{
		Type: "boolean",
	})

	return &jsonschema.Schema{
		Type:  "object",
		Title: "Extension overrides",
		AdditionalProperties: &jsonschema.Schema{
			Type:       "object",
			Properties: properties,
			Required:   []string{"state"},
		},
	}
}

// ConfigValidation is used to configure the project validation.
type ConfigValidation struct {
	// Ignore items from the validation.
	Ignore []ConfigValidationIgnoreItem `yaml:"ignore,omitempty"`

	IgnoreExtensions []ConfigValidationIgnoreExtension `yaml:"ignore_extensions,omitempty"`

	// PhpVersion sets the default PHP lint target for project extensions (e.g. "8.4").
	// Falls back to the project's php_version, then the minimum PHP version for each extension's Shopware constraint.
	// An extension's validation.php_version takes precedence.
	PhpVersion string `yaml:"php_version,omitempty"`
}

// ConfigValidationIgnoreItem is used to ignore items from the validation.
type ConfigValidationIgnoreItem struct {
	// The identifier of the item to ignore.
	Identifier string `yaml:"identifier"`
	// The path of the item to ignore.
	Path string `yaml:"path,omitempty"`
	// The message of the item to ignore.
	Message string `yaml:"message,omitempty"`
}

type ConfigValidationIgnoreExtension struct {
	// The name of the extension to ignore.
	Name string `yaml:"name"`
}

// ConfigContainer holds the settings of commands that run in a container.
type ConfigContainer struct {
	// Container engine for commands that run in a container. Without it the first installed engine is used, Docker before Podman. The SHOPWARE_CLI_CONTAINER_RUNTIME variable and the --runtime flag win over it.
	Runtime string `yaml:"runtime,omitempty" jsonschema:"enum=docker,enum=podman"`
}

type ConfigDocker struct {
	// PHP configuration for the Docker dev image
	PHP *ConfigDockerPHP `yaml:"php,omitempty"`
	// Per-service settings for the Docker dev environment: host port overrides and implementation variants.
	Services ConfigDockerServices `yaml:"services,omitempty"`
}

type ConfigDockerPHP struct {
	// PHP version (e.g. "8.3", "8.2"). Defaults to "8.3".
	Version string `yaml:"version,omitempty"`
	// Profiler to enable. Possible values: xdebug, blackfire, tideways, pcov, spx.
	Profiler string `yaml:"profiler,omitempty" jsonschema:"enum=xdebug,enum=blackfire,enum=tideways,enum=pcov,enum=spx"`
	// Blackfire server ID from your Blackfire account. Required when profiler is "blackfire".
	BlackfireServerID string `yaml:"blackfire_server_id,omitempty"`
	// Blackfire server token from your Blackfire account. Required when profiler is "blackfire".
	BlackfireServerToken string `yaml:"blackfire_server_token,omitempty"`
	// Tideways API key from your Tideways account. Required when profiler is "tideways".
	TidewaysAPIKey string `yaml:"tideways_api_key,omitempty"`
}

func (ConfigDockerPHP) JSONSchema() *jsonschema.Schema {
	properties := orderedmap.New[string, *jsonschema.Schema]()

	properties.Set("version", &jsonschema.Schema{
		Type:        "string",
		Description: "PHP version (e.g. \"8.3\", \"8.2\"). Defaults to \"8.3\".",
	})

	properties.Set("profiler", &jsonschema.Schema{
		Type:        "string",
		Enum:        []any{"xdebug", "blackfire", "tideways", "pcov", "spx"},
		Description: "Profiler to enable. Possible values: xdebug, blackfire, tideways, pcov, spx.",
	})

	properties.Set("blackfire_server_id", &jsonschema.Schema{
		Type:        "string",
		Description: "Blackfire server ID from your Blackfire account. Required when profiler is \"blackfire\".",
	})

	properties.Set("blackfire_server_token", &jsonschema.Schema{
		Type:        "string",
		Description: "Blackfire server token from your Blackfire account. Required when profiler is \"blackfire\".",
	})

	properties.Set("tideways_api_key", &jsonschema.Schema{
		Type:        "string",
		Description: "Tideways API key from your Tideways account. Required when profiler is \"tideways\".",
	})

	profilerConst := func(value string) *orderedmap.OrderedMap[string, *jsonschema.Schema] {
		m := orderedmap.New[string, *jsonschema.Schema]()
		m.Set("profiler", &jsonschema.Schema{Const: value})
		return m
	}

	return &jsonschema.Schema{
		Type:                 "object",
		Properties:           properties,
		AdditionalProperties: jsonschema.FalseSchema,
		AllOf: []*jsonschema.Schema{
			{
				If: &jsonschema.Schema{
					Properties: profilerConst("blackfire"),
					Required:   []string{"profiler"},
				},
				Then: &jsonschema.Schema{
					Required: []string{"blackfire_server_id", "blackfire_server_token"},
				},
			},
			{
				If: &jsonschema.Schema{
					Properties: profilerConst("tideways"),
					Required:   []string{"profiler"},
				},
				Then: &jsonschema.Schema{
					Required: []string{"tideways_api_key"},
				},
			},
		},
	}
}

type ConfigImageProxy struct {
	// The URL of the upstream server to proxy requests to when files are not found locally
	URL string `yaml:"url,omitempty"`
}

// DefaultShopURL is the URL a dev environment is reachable at with the default
// ports (and no proxy), matching the web service's default host port.
var DefaultShopURL = docker.DefaultShopURL

func NewConfig() *Config {
	return &Config{
		CompatibilityDate: compatibility.TodayDate(),
		Environments: map[string]*EnvironmentConfig{
			"local": {
				Type: "local",
				URL:  DefaultShopURL,
				AdminApi: &ConfigAdminApi{
					Username: "admin",
					Password: "shopware",
				},
			},
		},
	}
}

// WriteConfig Writes config in specified project dir under either
// its original location where it was read from (stored in `Config.storageLocation`),
// or the default recommended location.
func WriteConfig(cfg *Config, dir string) error {
	// Port overrides are machine-specific and live in the local override
	// file — keep them out of the committed configuration.
	cfg = cfg.withoutDockerPorts()

	var document yaml.Node
	if err := document.Encode(cfg); err != nil {
		return fmt.Errorf("cannot encode shop configuration: %w", err)
	}
	if cfg.hasSourceWhere {
		if dump := mappingValue(&document, "dump"); dump != nil {
			for i := 0; i+1 < len(dump.Content); i += 2 {
				if dump.Content[i].Value == "where" {
					dump.Content = append(dump.Content[:i], dump.Content[i+2:]...)
					break
				}
			}
			if len(cfg.sourceWhere) > 0 {
				var where yaml.Node
				if err := where.Encode(cfg.sourceWhere); err != nil {
					return fmt.Errorf("cannot encode dump conditions: %w", err)
				}
				dump.Content = append(dump.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "where"}, &where)
			}
		}
	}
	data, err := yaml.Marshal(&document)
	if err != nil {
		return fmt.Errorf("failed to marshal shop configuration: %w", err)
	}

	var filePath string
	if cfg.storageLocation == "" {
		// fallback to default recommended storage location
		filePath = filepath.Join(dir, ".config/shopware-project.yml")
	} else {
		if filepath.IsAbs(cfg.storageLocation) {
			filePath = cfg.storageLocation
		} else {
			filePath = filepath.Join(dir, cfg.storageLocation)
		}
	}

	err = os.MkdirAll(filepath.Dir(filePath), 0o755)
	if err != nil {
		return fmt.Errorf("failed to create all subfolders for %s: %w", filePath, err)
	}

	if err := os.WriteFile(filePath, data, 0o644); err != nil {
		return fmt.Errorf("failed to write shop configuration to %s: %w", filePath, err)
	}

	return nil
}

type tableCondition struct {
	table     string
	condition string
}

// UnmarshalYAML moves where values tagged with !append out of Where, so
// merging includes cannot replace the condition of an included config.
func (c *ConfigDump) UnmarshalYAML(node *yaml.Node) error {
	var appended []tableCondition

	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value != "where" || node.Content[i+1].Kind != yaml.MappingNode {
			continue
		}

		whereNode := node.Content[i+1]
		for k := 0; k+1 < len(whereNode.Content); k += 2 {
			value := whereNode.Content[k+1]
			if value.Tag != appendTag {
				continue
			}

			if condition := strings.TrimSpace(value.Value); condition != "" {
				appended = append(appended, tableCondition{table: whereNode.Content[k].Value, condition: condition})
			}
			value.Tag = "!!str"
		}
	}

	type plain ConfigDump
	if err := node.Decode((*plain)(c)); err != nil {
		return err
	}

	for _, entry := range appended {
		delete(c.Where, entry.table)
	}
	if len(c.Where) == 0 && len(appended) > 0 {
		c.Where = nil
	}
	c.whereAppend = appended

	return nil
}

// applyWhereAppend ANDs all collected !append conditions onto dump.where.
func (c *Config) applyWhereAppend() {
	if len(c.pendingWhereAppend) == 0 {
		return
	}

	if c.ConfigDump == nil {
		c.ConfigDump = &ConfigDump{}
	}

	for _, entry := range c.pendingWhereAppend {
		c.ConfigDump.mergeWhere(entry.table, entry.condition)
	}
	c.pendingWhereAppend = nil
}

func ReadConfig(ctx context.Context, fileName string, allowFallback bool) (*Config, error) {
	config, err := readConfig(ctx, fileName, allowFallback)
	if err != nil {
		return nil, err
	}
	config.applyWhereAppend()
	if err := config.validateSSHCachetool(); err != nil {
		return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
	}
	if err := config.validateSSHHosts(); err != nil {
		return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
	}
	return config, nil
}

// readConfig merges partial includes and local overrides before SSH validation.
func readConfig(ctx context.Context, fileName string, allowFallback bool) (*Config, error) {
	return readConfigWithContent(ctx, fileName, allowFallback, nil, false)
}

// readConfigWithContent behaves like readConfig, except when baseContent is
// non-nil it uses those bytes instead of reading fileName from disk while
// still composing its local override and includes. When quiet is true,
// deprecation and missing compatibility_date warnings are skipped.
func readConfigWithContent(ctx context.Context, fileName string, allowFallback bool, baseContent []byte, quiet bool) (*Config, error) {
	config := &Config{foundConfig: false}

	if baseContent == nil {
		_, err := os.Stat(fileName)

		if os.IsNotExist(err) {
			if !allowFallback {
				return nil, fmt.Errorf("cannot find project configuration file \"%s\", use shopware-cli project config init to create one", fileName)
			}

			// Even without a base config, a local override file (e.g. persisted
			// docker port overrides) must still apply.
			if _, err := applyLocalOverride(ctx, fileName, false, nil, config); err != nil {
				return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
			}

			if err := config.DockerServices().validate(); err != nil {
				return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
			}

			return fillEmptyConfig(config), nil
		}

		if err != nil {
			return nil, err
		}

		baseContent, err = os.ReadFile(fileName)
		if err != nil {
			return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
		}
	}

	// Retain the project's source conditions before local overrides and includes.
	source, err := parseConfigAsMap(fileName, baseContent)
	if err != nil {
		return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
	}
	dump, _ := source["dump"].(map[string]any)
	config.sourceWhere, _ = dump["where"].(map[string]any)
	config.hasSourceWhere = true

	merged, err := applyLocalOverride(ctx, fileName, true, baseContent, config)
	if err != nil {
		return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
	}

	if !merged {
		substitutedConfig := system.ExpandEnv(string(baseContent))
		if err := yaml.Unmarshal([]byte(substitutedConfig), config); err != nil {
			return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
		}
	}

	if err := config.DockerServices().validate(); err != nil {
		return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
	}

	config.foundConfig = true
	config.storageLocation = fileName
	if !quiet {
		warnDeprecatedTopLevelShop(ctx, fileName, config)
	}

	// Own conditions come after the ones of the includes.
	var ownWhereAppend []tableCondition
	if config.ConfigDump != nil {
		ownWhereAppend = config.ConfigDump.whereAppend
	}
	var includedWhereAppend []tableCondition

	if len(config.AdditionalConfigs) > 0 {
		for _, additionalConfigFile := range config.AdditionalConfigs {
			additionalConfig, err := readConfigWithContent(ctx, additionalConfigFile, allowFallback, nil, quiet)
			if err != nil {
				return nil, fmt.Errorf("cannot read included config %s: %w", additionalConfigFile, err)
			}

			includedWhereAppend = append(includedWhereAppend, additionalConfig.pendingWhereAppend...)

			err = mergo.Merge(config, additionalConfig, mergo.WithOverride, mergo.WithSliceDeepCopy)
			if err != nil {
				return nil, fmt.Errorf("cannot merge included config %s: %w", additionalConfigFile, err)
			}

			// Table lists add up, the project's own list must not drop the included tables.
			if config.ConfigDump != nil && additionalConfig.ConfigDump != nil {
				config.ConfigDump.NoData = appendMissing(config.ConfigDump.NoData, additionalConfig.ConfigDump.NoData)
				config.ConfigDump.Ignore = appendMissing(config.ConfigDump.Ignore, additionalConfig.ConfigDump.Ignore)
				config.ConfigDump.SkipCustomerDataTables = appendMissing(config.ConfigDump.SkipCustomerDataTables, additionalConfig.ConfigDump.SkipCustomerDataTables)
			}
			config.applyIncludedCachetoolEnabled(additionalConfig)
		}
	}

	config.pendingWhereAppend = slices.Concat(includedWhereAppend, ownWhereAppend)

	if !quiet && config.foundConfig && config.CompatibilityDate == "" {
		logging.FromContext(ctx).Warnf("Config %s is missing compatibility_date, defaulting to %s", fileName, compatibility.DefaultDate())
	}

	if err := compatibility.ValidateDate(config.CompatibilityDate); err != nil {
		return nil, fmt.Errorf("cannot read project config %s: %w", fileName, err)
	}

	return fillEmptyConfig(config), nil
}

// appendMissing appends the items of add that list does not contain yet.
func appendMissing(list []string, add []string) []string {
	for _, item := range add {
		if !slices.Contains(list, item) {
			list = append(list, item)
		}
	}

	return list
}

// applyLocalOverride decodes the project configuration with its local override
// file merged on top, when one exists. Without a base file (hasBase false) the
// override is applied to an empty document. It reports whether an override was
// found; the caller decodes the base file itself otherwise.
func applyLocalOverride(ctx context.Context, fileName string, hasBase bool, baseContent []byte, config *Config) (bool, error) {
	localFile := LocalConfigFileName(fileName)
	if _, err := os.Stat(localFile); err != nil {
		if !os.IsNotExist(err) {
			logging.FromContext(ctx).Warnf("Cannot access local config override %s: %v", localFile, err)
		}
		return false, nil
	}

	baseMap := map[string]any{}
	if hasBase {
		var err error
		if baseContent != nil {
			baseMap, err = parseConfigAsMap(fileName, baseContent)
		} else {
			baseMap, err = readConfigAsMap(fileName)
		}
		if err != nil {
			return false, err
		}
	}

	mergedMap, err := mergeLocalConfig(baseMap, localFile)
	if err != nil {
		return false, err
	}

	// Keep local additions pending while includes resolve the base condition.
	var localAppend []tableCondition
	dump, _ := mergedMap["dump"].(map[string]any)
	where, _ := dump["where"].(map[string]any)
	for table, value := range where {
		if combined, ok := value.(localWhereAppend); ok {
			where[table] = combined.base
			localAppend = append(localAppend, tableCondition{table: table, condition: combined.condition})
		}
	}
	mergedYAML, err := marshalMap(mergedMap)
	if err != nil {
		return false, err
	}

	if err := yaml.Unmarshal(mergedYAML, config); err != nil {
		return false, err
	}

	if config.ConfigDump != nil {
		config.ConfigDump.whereAppend = append(config.ConfigDump.whereAppend, localAppend...)
	}
	return true, nil
}

func warnDeprecatedTopLevelShop(ctx context.Context, fileName string, c *Config) {
	if !c.HasDeprecatedTopLevelShop() {
		return
	}

	deprecation.Warn(ctx, "config.top_level_shop", "Top-level url/admin_api in "+fileName, "2027-02-10", "environments.<name>.url and environments.<name>.admin_api")
}

func fillEmptyConfig(c *Config) *Config {
	if c.CompatibilityDate == "" {
		c.CompatibilityDate = compatibility.DefaultDate()
	}

	if c.Build == nil {
		c.Build = &ConfigBuild{}
	}

	return c
}

func (c Config) IsFallback() bool {
	return !c.foundConfig
}

// SearchConfigPath either returns the inputPath if not empty or
// searches for the config file in projectRoot based on documented priority.
// It logs warnings if further config files exists that aren't used
func SearchConfigPath(ctx context.Context, projectRoot string, inputPath string) string {
	if inputPath != "" {
		// user input has priority, regardless if the file exists at this point
		if filepath.IsAbs(inputPath) {
			return inputPath
		} else {
			return filepath.Join(projectRoot, inputPath)
		}
	}

	locations := []string{
		".config/shopware-project.yml", // recommended location
		".shopware-project.yaml",
		".shopware-project.yml",
	}

	for idx, loc := range locations {
		configPath := filepath.Join(projectRoot, loc)
		if _, err := os.Stat(configPath); err != nil {
			continue
		}

		if idx >= len(locations)-1 {
			// no further locations to check, so no warnings needed
			return configPath
		}

		// found config, but before returning check others and warn if they exists
		logger := logging.FromContext(ctx)
		for _, furherLoc := range locations[idx+1:] {
			furtherConfigPath := filepath.Join(projectRoot, furherLoc)
			if _, err := os.Stat(furtherConfigPath); err == nil {
				logger.Warnf(
					"Unused config found %s, the loaded config is %s",
					furtherConfigPath,
					configPath,
				)
			}
		}

		return configPath
	}

	// if no config exists, still return recommended path for failing downstream + error reporting
	return filepath.Join(projectRoot, locations[0])
}

// --- In-place url patching -------------------------------------------------
//
// `project proxy up` needs to repoint a project at its proxy hostname by
// changing just the `url:` key, and `proxy down` needs to put the old value
// back exactly. ReadConfig/WriteConfig cannot do this: WriteConfig re-marshals
// the whole Config struct, so it would reorder every key and drop the user's
// comments (a huge diff in a committed file for a one-line change), and
// ReadConfig merges the .local override and cannot tell an absent `url:` from
// an empty one. The helpers below therefore edit the YAML document in place
// (via yaml.Node), touching only the url keys and leaving everything else —
// comments, ordering, unknown keys — untouched.

// ConfigURLState captures the url values of a project config file
// (.config/shopware-project.yml) before proxy registration, so deregistration can
// restore them exactly. The rest of the CLI (dev TUI, admin API client)
// resolves the shop URL from these keys, which is why registration points
// them at the proxy hostname.
type ConfigURLState struct {
	// HasFile is false when the project has no config file; registration
	// then leaves the project config alone entirely.
	HasFile bool `json:"-"`
	// RootURL is the top-level url value. HasRoot false = key was absent.
	RootURL string `json:"root_url,omitempty"`
	HasRoot bool   `json:"had_root_url,omitempty"`
	// EnvURL is environments.<env>.url, which overrides the top-level url
	// in the dev TUI and the admin API client. HasEnv false = key absent.
	EnvURL string `json:"env_url,omitempty"`
	HasEnv bool   `json:"had_env_url,omitempty"`
}

// urlEnvKey resolves the environments map key the CLI would use: an explicit
// environment name, or "local" (mirroring Config.ResolveEnvironment).
func urlEnvKey(envName string) string {
	if envName == "" {
		return "local"
	}

	return envName
}

// ReadProjectURLState reads the current url values straight from the project
// config file (not the merged Config), tracking whether each key is present so
// a later restore can be exact. A missing file is not an error; it yields
// HasFile=false.
func ReadProjectURLState(configPath, envName string) (ConfigURLState, error) {
	_, root, err := loadConfigDoc(configPath)
	if os.IsNotExist(err) {
		return ConfigURLState{}, nil
	}
	if err != nil {
		return ConfigURLState{}, err
	}

	state := ConfigURLState{HasFile: true}

	if node := configMapValue(root, "url"); node != nil {
		state.RootURL, state.HasRoot = node.Value, true
	}

	if envURL := envURLNode(root, envName); envURL != nil {
		state.EnvURL, state.HasEnv = envURL.Value, true
	}

	return state, nil
}

// SetProjectURL points the project config's environment (or top-level) url at
// url in place, preserving comments, ordering and unknown keys.
func SetProjectURL(configPath, envName, url string) error {
	doc, root, err := loadConfigDoc(configPath)
	if err != nil {
		return err
	}

	env := envNode(root, envName)

	if env == nil || configMapValue(root, "url") != nil {
		setConfigURLValue(root, url)
	}

	if env != nil {
		setConfigURLValue(env, url)
	}

	return writeConfigDoc(configPath, doc)
}

// RestoreProjectURL restores the url values captured in prev; previously
// absent keys are removed again.
func RestoreProjectURL(configPath, envName string, prev ConfigURLState) error {
	doc, root, err := loadConfigDoc(configPath)
	if err != nil {
		return err
	}

	if prev.HasRoot {
		setConfigURLValue(root, prev.RootURL)
	} else {
		removeConfigMapKey(root, "url")
	}

	if env := envNode(root, envName); env != nil {
		if prev.HasEnv {
			setConfigURLValue(env, prev.EnvURL)
		} else {
			removeConfigMapKey(env, "url")
		}
	}

	return writeConfigDoc(configPath, doc)
}

// envNode returns the environments.<env> mapping node, or nil.
func envNode(root *yaml.Node, envName string) *yaml.Node {
	environments := configMapValue(root, "environments")
	if environments == nil || environments.Kind != yaml.MappingNode {
		return nil
	}

	env := configMapValue(environments, urlEnvKey(envName))
	if env == nil || env.Kind != yaml.MappingNode {
		return nil
	}

	return env
}

// envURLNode returns the environments.<env>.url value node, or nil.
func envURLNode(root *yaml.Node, envName string) *yaml.Node {
	env := envNode(root, envName)
	if env == nil {
		return nil
	}

	return configMapValue(env, "url")
}

func loadConfigDoc(path string) (*yaml.Node, *yaml.Node, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return nil, nil, fmt.Errorf("parsing %s: %w", path, err)
	}

	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("%s does not contain a YAML mapping", path)
	}

	return &doc, doc.Content[0], nil
}

// writeConfigDoc writes the document back with the indentation the file
// already uses, so a small edit does not reindent a committed file.
func writeConfigDoc(path string, doc *yaml.Node) error {
	indent := detectYAMLIndent(doc.Content[0])

	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(indent)
	if err := encoder.Encode(doc); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}

	return os.WriteFile(path, out.Bytes(), 0o644)
}

// Read positions from the parsed keys. Text in a block scalar may have
// arbitrary indentation and newly inserted nodes have no source position.
func detectYAMLIndent(root *yaml.Node) int {
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Column == 0 || value.Kind != yaml.MappingNode || value.Style&yaml.FlowStyle != 0 {
			continue
		}
		for j := 0; j < len(value.Content); j += 2 {
			child := value.Content[j]
			if child.Column > key.Column && child.Line > key.Line {
				return child.Column - key.Column
			}
		}
	}
	return 4
}

// configMapValue returns the value node for key in a mapping node, or nil.
func configMapValue(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}

	return nil
}

// setConfigURLValue updates the url key's value in a mapping node, appending
// the pair when the key is missing.
func setConfigURLValue(mapping *yaml.Node, value string) {
	if node := configMapValue(mapping, "url"); node != nil {
		node.SetString(value)
		return
	}

	keyNode := &yaml.Node{}
	keyNode.SetString("url")
	valueNode := &yaml.Node{}
	valueNode.SetString(value)

	mapping.Content = append(mapping.Content, keyNode, valueNode)
}

// removeConfigMapKey deletes key (and its value) from a mapping node.
func removeConfigMapKey(mapping *yaml.Node, key string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content = append(mapping.Content[:i], mapping.Content[i+2:]...)
			return
		}
	}
}

const appendTag = "!append"
