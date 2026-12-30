package shop

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

func mutableSSHNode(env *yaml.Node, name, configPath string, refs map[*yaml.Node]int) (*yaml.Node, error) {
	ssh := configMapValue(env, "ssh")
	switch {
	case ssh == nil:
		if inherited := resolveAlias(inheritedMappingValue(env, "ssh", map[*yaml.Node]bool{})); inherited != nil {
			if inherited.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("cannot edit environment %q: inherited environments.%s.ssh in %s is not a mapping", name, name, configPath)
			}
			ssh = flattenMapping(inherited, map[*yaml.Node]bool{})
		} else {
			ssh = &yaml.Node{
				Kind: yaml.MappingNode,
				Tag:  "!!map",
			}
		}
		env.Content = append(env.Content, scalarNode("ssh"), ssh)
		return ssh, nil
	case ssh.Kind == yaml.AliasNode:
		target := resolveAlias(ssh)
		if target == nil || target.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("cannot edit environment %q: environments.%s.ssh in %s is not a mapping", name, name, configPath)
		}
		cloned := flattenMapping(target, map[*yaml.Node]bool{})
		setConfigMapValue(env, "ssh", cloned)
		return cloned, nil
	case ssh.Kind != yaml.MappingNode:
		return nil, fmt.Errorf("cannot edit environment %q: environments.%s.ssh in %s is not a mapping", name, name, configPath)
	default:
		if err := rejectSharedAnchor(ssh, refs); err != nil {
			return nil, fmt.Errorf("cannot edit environment %q: %w", name, err)
		}
		return ssh, nil
	}
}

func referencedAnchors(doc *yaml.Node) map[*yaml.Node]int {
	refs := make(map[*yaml.Node]int)
	var visit func(*yaml.Node)
	visit = func(node *yaml.Node) {
		if node == nil {
			return
		}
		if node.Kind == yaml.AliasNode && node.Alias != nil {
			refs[node.Alias]++
		}
		for _, child := range node.Content {
			visit(child)
		}
	}
	visit(doc)
	return refs
}

func rejectSharedAnchor(node *yaml.Node, refs map[*yaml.Node]int) error {
	if node != nil && refs[node] > 0 {
		return fmt.Errorf("YAML anchor %q is referenced elsewhere", node.Anchor)
	}
	return nil
}

func resolveAlias(node *yaml.Node) *yaml.Node {
	visited := make(map[*yaml.Node]bool)
	for node != nil && node.Kind == yaml.AliasNode {
		if visited[node] {
			return nil
		}
		visited[node] = true
		node = node.Alias
	}
	return node
}

func isMergeKey(key *yaml.Node) bool {
	return key != nil && (key.Tag == "!!merge" || key.Value == "<<")
}

// inheritedMappingValue looks up key in mappings merged into mapping via `<<`.
func inheritedMappingValue(mapping *yaml.Node, key string, visited map[*yaml.Node]bool) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode || visited[mapping] {
		return nil
	}
	visited[mapping] = true

	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if !isMergeKey(mapping.Content[i]) {
			continue
		}
		for _, source := range mergeSources(mapping.Content[i+1]) {
			if direct := configMapValue(source, key); direct != nil {
				return direct
			}
			if nested := inheritedMappingValue(source, key, visited); nested != nil {
				return nested
			}
		}
	}
	return nil
}

func mergeSources(node *yaml.Node) []*yaml.Node {
	node = resolveAlias(node)
	if node == nil {
		return nil
	}
	switch node.Kind {
	case yaml.MappingNode:
		return []*yaml.Node{node}
	case yaml.SequenceNode:
		sources := make([]*yaml.Node, 0, len(node.Content))
		for _, item := range node.Content {
			if target := resolveAlias(item); target != nil && target.Kind == yaml.MappingNode {
				sources = append(sources, target)
			}
		}
		return sources
	case yaml.DocumentNode, yaml.ScalarNode, yaml.AliasNode:
		return nil
	default:
		return nil
	}
}

// flattenMapping creates an independent MappingNode containing all direct and
// `<<`-merged entries of src, without copying anchors so shared anchors remain
// unique in the document.
func flattenMapping(src *yaml.Node, visited map[*yaml.Node]bool) *yaml.Node {
	out := &yaml.Node{
		Kind: yaml.MappingNode,
		Tag:  "!!map",
	}
	seen := make(map[string]bool)
	var collect func(*yaml.Node)
	collect = func(m *yaml.Node) {
		if m == nil || m.Kind != yaml.MappingNode || visited[m] {
			return
		}
		visited[m] = true
		for i := 0; i+1 < len(m.Content); i += 2 {
			k, v := m.Content[i], m.Content[i+1]
			if isMergeKey(k) || seen[k.Value] {
				continue
			}
			seen[k.Value] = true
			out.Content = append(out.Content, cloneNodeWithoutAnchors(k), cloneNodeWithoutAnchors(v))
		}
		for i := 0; i+1 < len(m.Content); i += 2 {
			if !isMergeKey(m.Content[i]) {
				continue
			}
			for _, source := range mergeSources(m.Content[i+1]) {
				collect(source)
			}
		}
	}
	collect(src)
	return out
}

func cloneNodeWithoutAnchors(src *yaml.Node) *yaml.Node {
	if src == nil {
		return nil
	}
	clone := &yaml.Node{
		Kind:  src.Kind,
		Style: src.Style,
		Tag:   src.Tag,
		Value: src.Value,
		Alias: src.Alias,
	}
	if len(src.Content) > 0 {
		clone.Content = make([]*yaml.Node, len(src.Content))
		for i, child := range src.Content {
			clone.Content[i] = cloneNodeWithoutAnchors(child)
		}
	}
	return clone
}

func setConfigMapValue(mapping *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = value
			return
		}
	}
	mapping.Content = append(mapping.Content, scalarNode(key), value)
}

// setConfigScalarChecked sets key in a mapping node, appending it when missing
// and rejecting edits to values whose anchor is referenced elsewhere. An empty
// value removes the key.
func setConfigScalarChecked(mapping *yaml.Node, key, value, tag string, refs map[*yaml.Node]int) error {
	existing := configMapValue(mapping, key)
	if existing != nil {
		if err := rejectSharedAnchor(existing, refs); err != nil {
			return err
		}
	}
	if value == "" {
		removeConfigMapKey(mapping, key)
		return nil
	}

	if existing == nil {
		existing = &yaml.Node{}
		mapping.Content = append(mapping.Content, scalarNode(key), existing)
	}
	existing.Alias = nil
	existing.Content = nil
	existing.SetString(value)
	if tag != "!!str" {
		existing.Kind, existing.Tag, existing.Style = yaml.ScalarNode, tag, 0
	}
	return nil
}
