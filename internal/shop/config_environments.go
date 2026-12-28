package shop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/logging"
)

// The helpers below add, change and remove environments.<name> blocks of the
// project config in place (via yaml.Node), for the same reason as the url
// patching: comments, key order, ${VAR} references and unrelated settings of
// a committed file must survive a change to a single environment.

var environmentNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// ValidateEnvironmentName accepts letters, numbers and dashes.
func ValidateEnvironmentName(name string) error {
	if !environmentNamePattern.MatchString(name) {
		return errors.New("use letters, numbers and dashes, starting with a letter or number")
	}
	return nil
}

// EnvironmentChange describes an edit of one environment. Nil fields are left
// alone; an empty string or a zero port removes the key so the default applies.
type EnvironmentChange struct {
	// Name renames the environment.
	Name *string
	URL  *string

	Host         *string
	User         *string
	Port         *int
	Directory    *string
	IdentityFile *string
	PHPBinary    *string
}

// Empty reports whether the change leaves the environment untouched.
func (c EnvironmentChange) Empty() bool {
	return c.Name == nil && c.URL == nil && !c.ChangesSSH()
}

// ChangesSSH reports whether any SSH setting is included in the change.
func (c EnvironmentChange) ChangesSSH() bool {
	return c.Host != nil || c.User != nil || c.Port != nil || c.Directory != nil || c.IdentityFile != nil || c.PHPBinary != nil
}

// AddEnvironment appends environments.<name> to the project config file.
func AddEnvironment(configPath, name string, env *EnvironmentConfig) error {
	if err := ValidateEnvironmentName(name); err != nil {
		return fmt.Errorf("cannot add environment %q: %w", name, err)
	}
	if err := validateEnvironment(env); err != nil {
		return fmt.Errorf("cannot add environment %q: %w", name, err)
	}

	doc, root, err := loadEnvironmentConfigDoc(configPath)
	if err != nil {
		return err
	}

	environments := configMapValue(root, "environments")
	if environments == nil {
		// An explicit mapping would shadow the entire inherited collection.
		if inheritedMappingValue(root, "environments", map[*yaml.Node]bool{}) != nil {
			return fmt.Errorf("cannot add environment %q: the environments mapping in %s is inherited through a YAML merge", name, configPath)
		}
		environments = &yaml.Node{
			Kind: yaml.MappingNode,
			Tag:  "!!map",
		}
		root.Content = append(root.Content, scalarNode("environments"), environments)
	}
	if environments.Kind == yaml.ScalarNode && environments.ShortTag() == "!!null" {
		environments.Kind, environments.Tag, environments.Value = yaml.MappingNode, "!!map", ""
	}
	if environments.Kind != yaml.MappingNode {
		return fmt.Errorf("cannot add environment %q: environments in %s is not a mapping", name, configPath)
	}
	if effectiveMappingValue(environments, name) != nil {
		return fmt.Errorf("cannot add environment %q: it already exists in %s", name, configPath)
	}
	if source, err := findExternalEnvironmentSource(configPath, root, name); err != nil {
		return fmt.Errorf("cannot add environment %q: %w", name, err)
	} else if source != "" {
		return fmt.Errorf("cannot add environment %q: it already exists in %s", name, source)
	}

	// An empty mapping is encoded as {} after the last removal.
	if len(environments.Content) == 0 {
		environments.Style &^= yaml.FlowStyle
	}
	var envNode yaml.Node
	if err := envNode.Encode(env); err != nil {
		return fmt.Errorf("cannot add environment %q: %w", name, err)
	}
	environments.Content = append(environments.Content, scalarNode(name), &envNode)

	return writeConfigDoc(configPath, doc)
}

// UpdateEnvironment applies change to environments.<name> of the project config
// file. The resulting environment is validated before anything is written.
func UpdateEnvironment(configPath, name string, change EnvironmentChange) error {
	doc, root, err := loadEnvironmentConfigDoc(configPath)
	if err != nil {
		return err
	}

	environments := configMapValue(root, "environments")
	var env *yaml.Node
	if environments != nil && environments.Kind == yaml.MappingNode {
		env = configMapValue(environments, name)
	}
	if env == nil || env.Kind != yaml.MappingNode {
		return fmt.Errorf("cannot edit environment %q: it is not defined in %s", name, configPath)
	}

	refs := referencedAnchors(doc)
	if change.URL != nil || change.ChangesSSH() {
		if err := rejectSharedAnchor(env, refs); err != nil {
			return fmt.Errorf("cannot edit environment %q: %w", name, err)
		}
	}

	if change.URL != nil {
		if err := setConfigScalarChecked(env, "url", *change.URL, "!!str", refs); err != nil {
			return fmt.Errorf("cannot edit environment %q: %w", name, err)
		}
	}

	if change.ChangesSSH() {
		ssh, err := mutableSSHNode(env, name, configPath, refs)
		if err != nil {
			return err
		}

		var port *string
		if change.Port != nil {
			port = new("")
			if *change.Port != 0 {
				*port = strconv.Itoa(*change.Port)
			}
		}
		// A slice keeps the order of newly appended keys stable.
		for _, field := range []struct {
			key, tag string
			value    *string
		}{
			{"host", "!!str", change.Host},
			{"user", "!!str", change.User},
			{"port", "!!int", port},
			{"directory", "!!str", change.Directory},
			{"identity_file", "!!str", change.IdentityFile},
			{"php_binary", "!!str", change.PHPBinary},
		} {
			if field.value != nil {
				if err := setConfigScalarChecked(ssh, field.key, *field.value, field.tag, refs); err != nil {
					return fmt.Errorf("cannot edit environment %q: %w", name, err)
				}
			}
		}
	}

	targetName := name
	if change.Name != nil && *change.Name != name {
		if err := ValidateEnvironmentName(*change.Name); err != nil {
			return fmt.Errorf("cannot rename environment %q to %q: %w", name, *change.Name, err)
		}
		if effectiveMappingValue(environments, *change.Name) != nil {
			return fmt.Errorf("cannot rename environment %q to %q: it already exists in %s", name, *change.Name, configPath)
		}
		if source, err := findExternalEnvironmentSource(configPath, root, *change.Name); err != nil {
			return fmt.Errorf("cannot rename environment %q to %q: %w", name, *change.Name, err)
		} else if source != "" {
			return fmt.Errorf("cannot rename environment %q to %q: it already exists in %s", name, *change.Name, source)
		}
		if source, err := findExternalEnvironmentSource(configPath, root, name); err != nil {
			return fmt.Errorf("cannot rename environment %q to %q: %w", name, *change.Name, err)
		} else if source != "" {
			return fmt.Errorf("cannot rename environment %q to %q: %q is also defined in %s; rename or remove it there first", name, *change.Name, name, source)
		}
		for i := 0; i+1 < len(environments.Content); i += 2 {
			if environments.Content[i].Value == name {
				if err := rejectSharedAnchor(environments.Content[i], refs); err != nil {
					return fmt.Errorf("cannot rename environment %q to %q: %w", name, *change.Name, err)
				}
				environments.Content[i].SetString(*change.Name)
			}
		}
		targetName = *change.Name
	}

	if err := validateEnvironmentEdit(configPath, doc, name, targetName, change); err != nil {
		return fmt.Errorf("cannot edit environment %q: %w", name, err)
	}

	return writeConfigDoc(configPath, doc)
}

// RemoveEnvironment deletes environments.<name> from the project config file.
func RemoveEnvironment(configPath, name string) error {
	doc, root, err := loadEnvironmentConfigDoc(configPath)
	if err != nil {
		return err
	}

	source, err := findExternalEnvironmentSource(configPath, root, name)
	if err != nil {
		return fmt.Errorf("cannot remove environment %q: %w", name, err)
	}

	environments := configMapValue(root, "environments")
	// Removal only needs ownership of the key, even for an alias or a null value.
	if environments == nil || environments.Kind != yaml.MappingNode || configMapValue(environments, name) == nil {
		if source != "" {
			return fmt.Errorf("cannot remove environment %q: it is defined in %s, not %s", name, source, configPath)
		}
		return fmt.Errorf("cannot remove environment %q: it is not defined in %s", name, configPath)
	}
	if source != "" {
		return fmt.Errorf("cannot remove environment %q: it is also defined in %s; remove it there first", name, source)
	}

	if inheritedMappingValue(environments, name, map[*yaml.Node]bool{}) != nil {
		return fmt.Errorf("cannot remove environment %q: it is also inherited through a YAML merge in %s", name, configPath)
	}

	removeConfigMapKey(environments, name)
	if err := checkEnvironmentAliases(doc); err != nil {
		return fmt.Errorf("cannot remove environment %q: %w", name, err)
	}

	return writeConfigDoc(configPath, doc)
}

func validateEnvironmentEdit(configPath string, doc *yaml.Node, originalName, targetName string, change EnvironmentChange) error {
	if err := checkEnvironmentAliases(doc); err != nil {
		return err
	}

	// Compose the edited document with its local override and includes using
	// the same rules as ReadConfig, without modifying any file on disk.
	content, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	ctx := logging.WithLogger(context.Background(), zap.NewNop().Sugar())
	cfg, err := readConfigWithContent(ctx, configPath, false, content, true)
	if err != nil {
		return err
	}
	if targetName != originalName {
		if _, stillDefined := cfg.Environments[originalName]; stillDefined {
			return fmt.Errorf("%q is still defined after renaming", originalName)
		}
	}
	updated, ok := cfg.Environments[targetName]
	if !ok || updated == nil {
		return errors.New("expanded project config has no matching environment")
	}
	if change.ChangesSSH() && updated.Type != "ssh" {
		envType := updated.Type
		if envType == "" {
			envType = "local"
		}
		return fmt.Errorf("SSH settings cannot be changed on a %s environment", envType)
	}
	if err := validateEnvironment(updated); err != nil {
		return err
	}
	return change.checkEffectiveValues(content, targetName, updated)
}

func checkEnvironmentAliases(doc *yaml.Node) error {
	// Follow Content only. An Alias can still point to an anchor removed from
	// the document, or to an earlier occurrence of a reused anchor name.
	anchors := make(map[*yaml.Node]struct{})
	var aliases []*yaml.Node
	var visit func(*yaml.Node)
	visit = func(node *yaml.Node) {
		if node.Anchor != "" {
			anchors[node] = struct{}{}
		}
		if node.Kind == yaml.AliasNode {
			aliases = append(aliases, node)
		}
		for _, child := range node.Content {
			visit(child)
		}
	}
	visit(doc)
	for _, alias := range aliases {
		if _, ok := anchors[alias.Alias]; !ok {
			return fmt.Errorf("YAML anchor %q is still referenced", alias.Value)
		}
	}
	return nil
}

func loadEnvironmentConfigDoc(configPath string) (*yaml.Node, *yaml.Node, error) {
	doc, root, err := loadConfigDoc(configPath)
	if os.IsNotExist(err) {
		return nil, nil, fmt.Errorf("cannot find project configuration file %q, use shopware-cli project config init to create one", configPath)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read project config %s: %w", configPath, err)
	}
	return doc, root, nil
}

func validateEnvironment(env *EnvironmentConfig) error {
	if env == nil {
		return errors.New("it has no configuration")
	}
	if env.SSH == nil {
		if env.Type == "ssh" {
			return errors.New("ssh environments need ssh.host and ssh.directory")
		}
		return nil
	}
	if err := env.SSH.validateCachetool(); err != nil {
		return err
	}
	if err := env.SSH.Validate(); err != nil {
		return err
	}
	if len(env.SSH.Hosts) == 0 {
		if env.SSH.Port < 0 || env.SSH.Port > 65535 {
			return errors.New("ssh.port must be between 1 and 65535 or 0 for the default")
		}
		if err := ValidateSSHDirectory(env.SSH.Directory); err != nil {
			return fmt.Errorf("ssh.directory: %w", err)
		}
	}
	return nil
}

// ValidateSSHDirectory checks the absolute remote project path before saving.
func ValidateSSHDirectory(value string) error {
	if !strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\r\n\x00") {
		return errors.New("enter an absolute path, e.g. /var/www/shop/current")
	}
	return nil
}

func scalarNode(value string) *yaml.Node {
	node := &yaml.Node{}
	node.SetString(value)
	return node
}

// Compare only the fields the caller edited. Decode the proposed base file
// separately so clearing a key can legitimately reveal a YAML merge default.
func (c EnvironmentChange) checkEffectiveValues(content []byte, name string, effective *EnvironmentConfig) error {
	var base struct {
		Environments map[string]*EnvironmentConfig `yaml:"environments"`
	}
	if err := yaml.Unmarshal([]byte(system.ExpandEnv(string(content))), &base); err != nil {
		return err
	}
	proposed := base.Environments[name]
	if proposed == nil {
		return errors.New("edited environment is missing from the project file")
	}
	var want, got EnvironmentSSHConfig
	if proposed.SSH != nil {
		want = *proposed.SSH
	}
	if effective.SSH != nil {
		got = *effective.SSH
	}
	fields := []struct {
		key        string
		overridden bool
	}{
		{"url", c.URL != nil && proposed.URL != effective.URL},
		{"ssh.host", c.Host != nil && want.Host != got.Host},
		{"ssh.user", c.User != nil && want.User != got.User},
		{"ssh.port", c.Port != nil && want.Port != got.Port},
		{"ssh.directory", c.Directory != nil && want.Directory != got.Directory},
		{"ssh.identity_file", c.IdentityFile != nil && want.IdentityFile != got.IdentityFile},
		{"ssh.php_binary", c.PHPBinary != nil && want.PHPBinary != got.PHPBinary},
	}
	for _, field := range fields {
		if field.overridden {
			return fmt.Errorf("a local override or included config overrides %s, edit it there instead", field.key)
		}
	}
	return nil
}
