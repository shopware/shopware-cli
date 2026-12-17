package shop

import "gopkg.in/yaml.v3"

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
