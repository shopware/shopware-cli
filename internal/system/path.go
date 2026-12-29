package system

import "path/filepath"

// IsWithin reports whether path is directory or below it. It compares the
// absolute paths as they are, so resolve symlinks before when they matter.
func IsWithin(directory, path string) bool {
	relative, err := filepath.Rel(directory, path)

	return err == nil && filepath.IsLocal(relative)
}
