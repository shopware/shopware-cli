package shop

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/shopware/shopware-cli/internal/system"
)

type envPresence int

const (
	envAbsent envPresence = iota
	envDefined
	envReset
)

// effectiveMappingValue follows aliases and YAML merges for lookups only.
// Writers must still locate the key they own in the original mapping.
func effectiveMappingValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	value := configMapValue(mapping, key)
	if value == nil {
		value = inheritedMappingValue(mapping, key, map[*yaml.Node]bool{})
	}
	return resolveAlias(value)
}

func mappingEnvironmentPresence(root *yaml.Node, name string) envPresence {
	environments := effectiveMappingValue(root, "environments")
	if environments == nil {
		return envAbsent
	}
	env := effectiveMappingValue(environments, name)
	if env == nil {
		if environments.Tag == "!override" || environments.Tag == "!reset" {
			return envReset
		}
		return envAbsent
	}
	// A reset clears the old value before merging the supplied replacement.
	if env.Tag == "!reset" && env.Kind != yaml.MappingNode {
		return envReset
	}
	return envDefined
}

func mappingIncludePaths(root *yaml.Node) []string {
	include := effectiveMappingValue(root, "include")
	if include == nil || include.Kind != yaml.SequenceNode {
		return nil
	}
	paths := make([]string, 0, len(include.Content))
	for _, item := range include.Content {
		resolved := resolveAlias(item)
		if resolved != nil && resolved.Kind == yaml.ScalarNode && resolved.Value != "" {
			paths = append(paths, system.ExpandEnv(resolved.Value))
		}
	}
	return paths
}

func effectiveIncludePaths(baseRoot, localRoot *yaml.Node) []string {
	if localInclude := effectiveMappingValue(localRoot, "include"); localInclude != nil {
		switch localInclude.Tag {
		case "!reset", "!override":
			return mappingIncludePaths(localRoot)
		}
	}
	return append(mappingIncludePaths(baseRoot), mappingIncludePaths(localRoot)...)
}

func loadYAMLRoot(path string, optional bool) (*yaml.Node, bool, error) {
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) && optional {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("cannot read project config %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return nil, false, fmt.Errorf("parsing %s: %w", path, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, false, nil
	}
	return doc.Content[0], true, nil
}

// findExternalEnvironmentSource reports the local override or included config
// file that supplies environments.<name>, or "" when no external file defines
// it.
func findExternalEnvironmentSource(configPath string, root *yaml.Node, name string) (string, error) {
	localPath := LocalConfigFileName(configPath)
	localRoot, hasLocal, err := loadYAMLRoot(localPath, true)
	if err != nil {
		return "", err
	}
	if hasLocal && mappingEnvironmentPresence(localRoot, name) == envDefined {
		return localPath, nil
	}

	visited := map[string]bool{}
	var search func(paths []string) (string, error)
	search = func(paths []string) (string, error) {
		for _, incPath := range paths {
			if visited[incPath] {
				continue
			}
			visited[incPath] = true

			incRoot, hasInc, err := loadYAMLRoot(incPath, false)
			if err != nil {
				return "", err
			}
			incLocalPath := LocalConfigFileName(incPath)
			incLocalRoot, hasIncLocal, err := loadYAMLRoot(incLocalPath, true)
			if err != nil {
				return "", err
			}

			localState := envAbsent
			if hasIncLocal {
				localState = mappingEnvironmentPresence(incLocalRoot, name)
			}
			if localState == envDefined {
				return incLocalPath, nil
			}
			if localState != envReset && hasInc && mappingEnvironmentPresence(incRoot, name) == envDefined {
				return incPath, nil
			}

			if found, err := search(effectiveIncludePaths(incRoot, incLocalRoot)); err != nil || found != "" {
				return found, err
			}
		}
		return "", nil
	}
	return search(effectiveIncludePaths(root, localRoot))
}
