package shop

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// EnvironmentSSHHostConfig inherits unset scalar fields from the common SSH
// configuration. Shared replaces the entire common block when set; shared lists
// are never merged with the common block.
type EnvironmentSSHHostConfig struct {
	// Replaces the entire common hooks block when supplied.
	Hooks        *EnvironmentSSHDeploymentHooks `yaml:"hooks,omitempty"`
	Cachetool    *EnvironmentSSHCachetoolConfig `yaml:"cachetool,omitempty"`
	Host         string                         `yaml:"host" jsonschema:"required"`
	User         string                         `yaml:"user,omitempty"`
	BecomeUser   string                         `yaml:"become_user,omitempty"`
	HTTPUser     string                         `yaml:"http_user,omitempty"`
	Port         int                            `yaml:"port,omitempty"`
	Directory    string                         `yaml:"directory,omitempty"`
	IdentityFile string                         `yaml:"identity_file,omitempty"`
	PHPBinary    string                         `yaml:"php_binary,omitempty"`
	// Replaces the entire common shared block when supplied.
	Shared *EnvironmentSSHSharedConfig `yaml:"shared,omitempty"`
}

type SSHHost struct {
	Name   string
	Config *EnvironmentSSHConfig
}

var sshHostLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var sshAccountName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*\$?$`)

// Validate checks a complete SSH configuration, including inherited host settings.
func (c *EnvironmentSSHConfig) Validate() error {
	_, _, err := c.ResolveHosts()
	return err
}

// validateSSHHosts validates SSH environments after configuration includes and overrides are resolved.
func (c *Config) validateSSHHosts() error {
	for _, name := range slices.Sorted(maps.Keys(c.Environments)) {
		env := c.Environments[name]
		if env == nil || (env.Type != "ssh" && env.SSH == nil) {
			continue
		}
		if err := env.SSH.Validate(); err != nil {
			return fmt.Errorf("cannot validate environment %q: %w", name, err)
		}
	}
	return nil
}

// ResolveHosts returns independent transport configurations in stable name order.
// It is intentionally not called while loading partial YAML includes.
func (c *EnvironmentSSHConfig) ResolveHosts() ([]SSHHost, string, error) {
	if c == nil {
		return nil, "", errors.New("ssh environment requires ssh.host")
	}
	if c.Parallelism < 0 || c.Parallelism > 32 {
		return nil, "", errors.New("ssh.parallelism must be between 0 and 32")
	}
	if c.Host != "" && len(c.Hosts) != 0 {
		return nil, "", errors.New("ssh.host and ssh.hosts are mutually exclusive")
	}
	if len(c.Hosts) == 0 {
		if c.MigrationHost != "" {
			return nil, "", errors.New("ssh.migration_host must name an entry in ssh.hosts")
		}
		member := cloneSSHMember(c)
		if err := validateSSHMember(member); err != nil {
			return nil, "", err
		}
		return []SSHHost{{Config: member}}, "", nil
	}
	names := make([]string, 0, len(c.Hosts))
	for name := range c.Hosts {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !sshHostLabel.MatchString(name) {
			return nil, "", fmt.Errorf("invalid ssh.hosts label %q: use 1-128 letters, digits, dots, underscores or hyphens, starting with a letter or digit", name)
		}
	}
	primary := c.MigrationHost
	if primary == "" && len(names) == 1 {
		primary = names[0]
	}
	if primary == "" {
		return nil, "", errors.New("ssh.migration_host is required with multiple hosts")
	}
	if _, ok := c.Hosts[primary]; !ok {
		return nil, "", errors.New("ssh.migration_host must name an entry in ssh.hosts")
	}
	type endpoint struct {
		host, user, directory string
		port                  int
	}
	seen := make(map[endpoint]string)
	hosts := make([]SSHHost, 0, len(names))
	for _, name := range names {
		override := c.Hosts[name]
		if override == nil {
			return nil, "", fmt.Errorf("ssh.hosts.%s must not be null", name)
		}
		member := *c
		if c.Cachetool != nil {
			cachetool := *c.Cachetool
			if cachetool.Enabled != nil {
				cachetool.Enabled = new(*cachetool.Enabled)
			}
			member.Cachetool = &cachetool
		}
		member.Host = override.Host
		for _, field := range []struct {
			target *string
			value  string
		}{
			{
				&member.User,
				override.User,
			},
			{
				&member.HTTPUser,
				override.HTTPUser,
			},
			{
				&member.BecomeUser,
				override.BecomeUser,
			},
			{
				&member.Directory,
				override.Directory,
			},
			{
				&member.IdentityFile,
				override.IdentityFile,
			},
			{
				&member.PHPBinary,
				override.PHPBinary,
			},
		} {
			if field.value != "" {
				*field.target = field.value
			}
		}
		if override.Port != 0 {
			member.Port = override.Port
		}
		if override.Cachetool != nil {
			member.Cachetool = override.Cachetool
		}
		if override.Hooks != nil {
			member.Hooks = override.Hooks
		}
		if override.Shared != nil {
			member.Shared = override.Shared
		}
		resolved := cloneSSHMember(&member)
		if err := validateSSHMember(resolved); err != nil {
			return nil, "", fmt.Errorf("ssh.hosts.%s: %w", name, err)
		}
		port := resolved.Port
		if port == 0 {
			port = 22
		}
		key := endpoint{resolved.Host, resolved.User, resolved.Directory, port}
		if previous, ok := seen[key]; ok {
			return nil, "", fmt.Errorf("ssh.hosts.%s and ssh.hosts.%s target the same host, user, port and directory", previous, name)
		}
		seen[key] = name
		hosts = append(hosts, SSHHost{Name: name, Config: resolved})
	}
	return hosts, primary, nil
}

// validateSSHMember requires a host and directory and validates the resolved shared paths.
func validateSSHMember(c *EnvironmentSSHConfig) error {
	if c.BecomeUser != "" && !sshAccountName.MatchString(c.BecomeUser) {
		return errors.New("cannot configure ssh.become_user: expected a Unix user name")
	}
	if c.HTTPUser != "" && !sshAccountName.MatchString(c.HTTPUser) {
		return errors.New("cannot configure ssh.http_user: expected a Unix user name or numeric UID")
	}
	if c.Hooks != nil && c.Hooks.TimeoutSeconds < 0 {
		return errors.New("cannot configure ssh.hooks.timeout_seconds: must be zero or positive")
	}
	if c.Host == "" {
		return errors.New("ssh environment requires ssh.host")
	}
	if !validSSHDestinationPart(c.Host) {
		return errors.New("cannot configure ssh.host: expected a host name or IP address")
	}
	if !validSSHDestinationPart(c.User) {
		return errors.New("cannot configure ssh.user: expected a user name")
	}
	if c.Directory == "" {
		return errors.New("ssh environment requires ssh.directory")
	}
	_, _, err := c.SharedPaths()
	return err
}

// validSSHDestinationPart rejects values the ssh client would read as an
// option or split into several arguments.
func validSSHDestinationPart(value string) bool {
	return !strings.HasPrefix(value, "-") && !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

// cloneSSHMember copies a resolved host without retaining group settings or mutable shared slices.
func cloneSSHMember(c *EnvironmentSSHConfig) *EnvironmentSSHConfig {
	member := *c
	if c.Hooks != nil {
		hooks := *c.Hooks
		hooks.Pre = slices.Clone(hooks.Pre)
		hooks.Post = slices.Clone(hooks.Post)
		member.Hooks = &hooks
	}
	if c.Cachetool != nil {
		cachetool := *c.Cachetool
		if cachetool.Enabled != nil {
			cachetool.Enabled = new(*cachetool.Enabled)
		}
		member.Cachetool = &cachetool
	}
	member.Hosts, member.MigrationHost, member.Parallelism = nil, "", 0
	member.PHPArgs = slices.Clone(c.PHPArgs)
	if c.Shared != nil {
		shared := *c.Shared
		if shared.Files != nil {
			shared.Files = new(slices.Clone(*shared.Files))
		}
		if shared.Directories != nil {
			shared.Directories = new(slices.Clone(*shared.Directories))
		}
		member.Shared = &shared
	}
	return &member
}
