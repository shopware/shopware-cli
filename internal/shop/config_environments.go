package shop

import (
	"errors"
	"fmt"
	"os"
	"regexp"

	"gopkg.in/yaml.v3"
)

// The helpers below add and remove environments.<name> blocks of the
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
		environments = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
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
	return env.SSH.Validate()
}

func scalarNode(value string) *yaml.Node {
	node := &yaml.Node{}
	node.SetString(value)
	return node
}
