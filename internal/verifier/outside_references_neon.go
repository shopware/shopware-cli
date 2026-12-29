package verifier

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// optionalInNeon matches the output directory of PHPStan and excludes that may
// be missing.
var optionalInNeon = regexp.MustCompile(`\btmpDir\s*:|\(\?\)`)

// findNeonReferences returns the PHPStan config itself and the existing paths
// that it and the configs it includes need.
func findNeonReferences(config string) []toolReference {
	references := existingReferences(config, config)

	// The list grows by the paths of every config in it.
	for i := 0; i < len(references); i++ {
		file := references[i].path
		if !isNeon(file) {
			continue
		}

		for _, reference := range existingReferences(file, pathsInNeon(file)...) {
			known := slices.ContainsFunc(references, func(other toolReference) bool {
				return other.path == reference.path
			})

			if !known {
				references = append(references, reference)
			}
		}
	}

	return references
}

// isNeon also accepts names such as phpstan.neon.dist.
func isNeon(path string) bool {
	return strings.Contains(filepath.Base(path), ".neon")
}

// pathsInNeon returns the relative paths in a PHPStan config that leave its
// directory or name another config, and that PHPStan cannot run without.
func pathsInNeon(file string) []string {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil
	}

	var paths []string

	for line := range strings.Lines(string(content)) {
		line = withoutNeonComment(line)
		if optionalInNeon.MatchString(line) {
			continue
		}

		for _, value := range strings.FieldsFunc(line, separatesNeonValues) {
			if isRequiredPath(value) {
				paths = append(paths, value)
			}
		}
	}

	return paths
}

// isRequiredPath leaves out values with a placeholder such as %rootDir%, which
// PHPStan resolves, and patterns, which may match nothing.
func isRequiredPath(value string) bool {
	if strings.HasPrefix(value, "/") || strings.ContainsAny(value, "%*?") {
		return false
	}

	return strings.HasPrefix(strings.TrimPrefix(value, "./"), "../") || isNeon(value)
}

func separatesNeonValues(char rune) bool {
	return strings.ContainsRune(" \t\r\n'\",:()[]{}", char)
}

// withoutNeonComment cuts the line at a # that starts the line or follows a
// space.
func withoutNeonComment(line string) string {
	line, _, _ = strings.Cut(" "+strings.TrimSpace(line), " #")

	return line
}
