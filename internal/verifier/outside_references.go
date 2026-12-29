package verifier

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/shopware/shopware-cli/internal/orchestration"
)

// OutsideReferenceError reports a path outside an extension that a tool needs
// and that a container does not have.
type OutsideReferenceError struct {
	// File is the referring file, relative to the extension.
	File string
	// Path is the absolute path it refers to.
	Path string
	// StartDirectory is the closest directory that contains the extension and
	// everything it refers to. A container started from there has all files.
	// It is empty when that directory cannot be mounted.
	StartDirectory string
	// ExtensionPath is the path of the extension relative to StartDirectory.
	ExtensionPath string
}

func (e *OutsideReferenceError) Error() string {
	return fmt.Sprintf("cannot run in a container, %s refers to %s outside the extension", e.File, e.Path)
}

// CheckOutsideReferences returns an OutsideReferenceError when the named tools
// need a path outside the extension in root that a container does not have.
// The function missing returns the path the container lacks to open a host
// path, or an empty string.
func CheckOutsideReferences(root string, tools []string, missing func(path string) string) error {
	references := findToolReferences(root, tools)

	for _, reference := range references {
		if path := missing(reference.path); path != "" {
			return newOutsideReferenceError(root, reference.file, path, references)
		}
	}

	return nil
}

func newOutsideReferenceError(root, file, path string, references []toolReference) error {
	file, err := filepath.Rel(root, file)
	if err != nil {
		return fmt.Errorf("cannot find path: %w", err)
	}

	problem := &OutsideReferenceError{File: file, Path: path}

	paths := make([]string, 0, len(references))
	for _, reference := range references {
		paths = append(paths, reference.path)
	}

	start, ok := orchestration.StartDirectory(root, paths)
	if !ok {
		return problem
	}

	extensionPath, err := filepath.Rel(start, root)
	if err != nil {
		return fmt.Errorf("cannot find path: %w", err)
	}

	problem.StartDirectory, problem.ExtensionPath = start, extensionPath

	return problem
}

// toolReference is an existing path that a tool needs because a file of the
// extension names it. A config is a reference to itself, because it can be a
// symlink and a tool falls back to the bundled config without its target.
// Symlinks in the paths are kept, because the tools use them as well.
type toolReference struct {
	file string
	path string
}

// findToolReferences returns what the named tools need for the extension in
// root. PHP configs are not searched, because they can compute their paths and
// a missing file stops the tool with a clear error.
func findToolReferences(root string, tools []string) []toolReference {
	var references []toolReference

	for _, tool := range tools {
		switch tool {
		case PhpStan{}.Name():
			if config := (PhpStan{}).configFile(root); config != "" {
				references = append(references, findNeonReferences(config)...)
			}

			references = append(references, findLocalPackages(root)...)
		case Rector{}.Name():
			config := filepath.Join(root, rectorConfig)
			references = append(references, existingReferences(config, config)...)
			references = append(references, findLocalPackages(root)...)
		case PHPCSFixer{}.Name():
			config := filepath.Join(root, phpCSFixerConfig)
			references = append(references, existingReferences(config, config)...)
		}
	}

	return references
}

// existingReferences returns a reference from file to each path that exists.
// Relative paths start at the directory of file.
func existingReferences(file string, paths ...string) []toolReference {
	var references []toolReference

	for _, path := range paths {
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(file), path)
		}

		if _, err := os.Stat(path); err == nil {
			references = append(references, toolReference{file: file, path: path})
		}
	}

	return references
}

// findLocalPackages returns the directories of the path repositories in the
// composer.json of root.
func findLocalPackages(root string) []toolReference {
	file := filepath.Join(root, "composer.json")

	content, err := os.ReadFile(file)
	if err != nil {
		return nil
	}

	var composer map[string]any
	if err := json.Unmarshal(content, &composer); err != nil {
		return nil
	}

	var directories []string

	for _, repository := range composerPathRepositories(composer) {
		if url, ok := repository["url"].(string); ok && url != "" {
			directories = append(directories, withoutPattern(url))
		}
	}

	return existingReferences(file, directories...)
}

// withoutPattern reduces a pattern such as ../packages/* to the directory that
// Composer searches.
func withoutPattern(path string) string {
	start := strings.IndexAny(path, "*?[{")
	if start < 0 {
		return path
	}

	directory, _ := filepath.Split(path[:start])

	return directory
}
