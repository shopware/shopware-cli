package shop

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/shopware/shopware-cli/internal/system"
)

// LocalConfigFileName returns the path of the local override file belonging to
// the given project configuration file.
func LocalConfigFileName(fileName string) string {
	ext := ""
	base := fileName

	if strings.HasSuffix(fileName, ".yaml") {
		ext = ".yaml"
		base = strings.TrimSuffix(fileName, ".yaml")
	} else if strings.HasSuffix(fileName, ".yml") {
		ext = ".yml"
		base = strings.TrimSuffix(fileName, ".yml")
	}

	return base + ".local" + ext
}

// mergeLocalConfig reads a local override file and merges it into the base
// config map. It supports !reset and !override YAML tags.
func mergeLocalConfig(baseMap map[string]any, localFileName string) (map[string]any, error) {
	if _, err := os.Stat(localFileName); os.IsNotExist(err) {
		return baseMap, nil
	}

	localBytes, err := os.ReadFile(localFileName)
	if err != nil {
		return nil, fmt.Errorf("reading local config %s: %w", localFileName, err)
	}

	substituted := system.ExpandEnv(string(localBytes))

	var localNode yaml.Node
	if err := yaml.Unmarshal([]byte(substituted), &localNode); err != nil {
		return nil, fmt.Errorf("parsing local config %s: %w", localFileName, err)
	}

	if localNode.Kind == 0 {
		return baseMap, nil
	}

	resetPaths := make(map[string]bool)
	overridePaths := make(map[string]bool)
	collectTaggedPaths(&localNode, "", resetPaths, overridePaths)

	appended := takeAppendTags(&localNode)

	var localMap map[string]any
	if err := localNode.Decode(&localMap); err != nil {
		return nil, fmt.Errorf("decoding local config %s: %w", localFileName, err)
	}

	if localMap == nil {
		return baseMap, nil
	}

	normalizeTimestamps(localMap)
	restoreAppendTags(localMap, appended)

	for p := range resetPaths {
		deleteAtPath(baseMap, p)
	}

	mergeMap(baseMap, localMap, "", overridePaths)

	return baseMap, nil
}

func collectTaggedPaths(node *yaml.Node, currentPath string, resetPaths, overridePaths map[string]bool) {
	if node == nil {
		return
	}

	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			collectTaggedPaths(child, currentPath, resetPaths, overridePaths)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			keyNode := node.Content[i]
			valNode := node.Content[i+1]
			childPath := joinPath(currentPath, keyNode.Value)

			switch valNode.Tag {
			case "!reset":
				resetPaths[childPath] = true
				valNode.Tag = ""
			case "!override":
				overridePaths[childPath] = true
				valNode.Tag = ""
			}

			collectTaggedPaths(valNode, childPath, resetPaths, overridePaths)
		}
	case yaml.SequenceNode:
		switch node.Tag {
		case "!reset":
			resetPaths[currentPath] = true
			node.Tag = ""
		case "!override":
			overridePaths[currentPath] = true
			node.Tag = ""
		}

		for i, child := range node.Content {
			collectTaggedPaths(child, fmt.Sprintf("%s[%d]", currentPath, i), resetPaths, overridePaths)
		}
	case yaml.ScalarNode, yaml.AliasNode:
	}
}

func joinPath(parent, key string) string {
	if parent == "" {
		return key
	}

	return parent + "." + key
}

func deleteAtPath(m map[string]any, path string) {
	parts := strings.Split(path, ".")
	current := m

	for i, part := range parts {
		if i == len(parts)-1 {
			delete(current, part)
			return
		}

		next, ok := current[part]
		if !ok {
			return
		}

		nextMap, ok := next.(map[string]any)
		if !ok {
			return
		}

		current = nextMap
	}
}

func mergeMap(dst, src map[string]any, currentPath string, overridePaths map[string]bool) {
	for key, srcVal := range src {
		childPath := joinPath(currentPath, key)

		if overridePaths[childPath] {
			dst[key] = srcVal
			continue
		}

		dstVal, exists := dst[key]
		if !exists {
			dst[key] = srcVal
			continue
		}

		if srcAppend, ok := srcVal.(appendValue); ok {
			switch d := dstVal.(type) {
			case string:
				dst[key] = localWhereAppend{
					base:      d,
					condition: string(srcAppend),
				}
				continue
			case appendValue:
				dst[key] = appendValue("(" + string(d) + ") AND (" + string(srcAppend) + ")")
				continue
			}
		}

		dstMap, dstIsMap := dstVal.(map[string]any)
		srcMap, srcIsMap := srcVal.(map[string]any)

		if dstIsMap && srcIsMap {
			mergeMap(dstMap, srcMap, childPath, overridePaths)
			continue
		}

		dstSlice, dstIsSlice := dstVal.([]any)
		srcSlice, srcIsSlice := srcVal.([]any)

		if dstIsSlice && srcIsSlice {
			dst[key] = append(dstSlice, srcSlice...)
			continue
		}

		dst[key] = srcVal
	}
}

func readConfigAsMap(fileName string) (map[string]any, error) {
	fileHandle, err := os.ReadFile(fileName)
	if err != nil {
		return nil, fmt.Errorf("reading config %s: %w", fileName, err)
	}

	return parseConfigAsMap(fileName, fileHandle)
}

func parseConfigAsMap(fileName string, content []byte) (map[string]any, error) {
	substituted := system.ExpandEnv(string(content))

	var node yaml.Node
	if err := yaml.Unmarshal([]byte(substituted), &node); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", fileName, err)
	}
	appended := takeAppendTags(&node)

	var m map[string]any
	if err := node.Decode(&m); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", fileName, err)
	}

	if m == nil {
		m = make(map[string]any)
	}

	normalizeTimestamps(m)
	restoreAppendTags(m, appended)

	return m, nil
}

// normalizeTimestamps undoes yaml.v3's implicit !!timestamp resolution. An
// unquoted scalar like `compatibility_date: 2026-08-01` decodes into a
// time.Time when the target is `any`, and would re-marshal as an RFC3339
// timestamp after the local-override merge. The config schema only contains
// date strings, so convert them back to their textual form.
func normalizeTimestamps(m map[string]any) {
	for key, value := range m {
		m[key] = normalizeTimestampValue(value)
	}
}

func normalizeTimestampValue(value any) any {
	switch v := value.(type) {
	case time.Time:
		// Compare the wall-clock fields in the value's own location; Truncate
		// would round against the zero time in UTC and drop a non-UTC midnight.
		if v.Hour() == 0 && v.Minute() == 0 && v.Second() == 0 && v.Nanosecond() == 0 {
			return v.Format(time.DateOnly)
		}
		return v.Format(time.RFC3339)
	case map[string]any:
		normalizeTimestamps(v)
		return v
	case []any:
		for i, item := range v {
			v[i] = normalizeTimestampValue(item)
		}
		return v
	}

	return value
}

func marshalMap(m map[string]any) ([]byte, error) {
	return yaml.Marshal(m)
}

// localWhereAppend keeps the base replaceable until includes are resolved.
type localWhereAppend struct {
	base      string
	condition string
}

// appendValue preserves a dump.where !append tag through generic map merging.
type appendValue string

func (v appendValue) MarshalYAML() (any, error) {
	return &yaml.Node{
		Kind:  yaml.ScalarNode,
		Tag:   appendTag,
		Value: string(v),
	}, nil
}

// takeAppendTags clears the !append tags below dump.where, so the node decodes
// into a generic map, and returns the tagged table names.
func takeAppendTags(node *yaml.Node) map[string]bool {
	if node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		node = node.Content[0]
	}

	tables := map[string]bool{}
	dump := mappingValue(node, "dump")
	where := mappingValue(dump, "where")
	if where == nil {
		return tables
	}

	for i := 0; i+1 < len(where.Content); i += 2 {
		if where.Content[i+1].Tag == appendTag {
			where.Content[i+1].Tag = "!!str"
			tables[where.Content[i].Value] = true
		}
	}

	return tables
}

func restoreAppendTags(m map[string]any, tables map[string]bool) {
	if len(tables) == 0 {
		return
	}

	dump, _ := m["dump"].(map[string]any)
	where, _ := dump["where"].(map[string]any)
	for table := range tables {
		if condition, ok := where[table].(string); ok {
			where[table] = appendValue(condition)
		}
	}
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}

	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}

	return nil
}
