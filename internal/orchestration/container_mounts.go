package orchestration

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/system"
)

// containerMounts are the host directories a container sees.
type containerMounts []runtime.ContainerMount

// add mounts the host path writable at the same path, so arguments that name it
// stay valid. A symlinked path is also mounted at its real path, because tools
// resolve symlinks and then open files there.
func (m *containerMounts) add(path string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("cannot find path: %w", err)
	}

	m.mount(runtime.ContainerMount{Source: resolved, Target: resolved})
	m.mount(runtime.ContainerMount{Source: resolved, Target: path})

	return nil
}

// addWorkingDirectory mounts the working directory of the host CLI. Outside
// the other mounts it is read-only. In one of imagePaths a command sees the
// directory of the image instead of the one of the host.
func (m *containerMounts) addWorkingDirectory(directory string) error {
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return fmt.Errorf("cannot find path: %w", err)
	}

	if m.contains(resolved) {
		return m.add(directory)
	}

	for _, target := range []string{resolved, directory} {
		if !slices.Contains(imagePaths, target) {
			m.mount(runtime.ContainerMount{Source: resolved, Target: target, ReadOnly: true})
		}
	}

	return nil
}

// mount appends the mount unless its target is mounted already.
func (m *containerMounts) mount(mount runtime.ContainerMount) {
	exists := slices.ContainsFunc(*m, func(existing runtime.ContainerMount) bool {
		return existing.Target == mount.Target
	})

	if !exists {
		*m = append(*m, mount)
	}
}

// contains reports whether path is a mounted directory or below one.
func (m *containerMounts) contains(path string) bool {
	return slices.ContainsFunc(*m, func(mount runtime.ContainerMount) bool {
		return system.IsWithin(mount.Target, path)
	})
}

// MissingPath returns what a container with mounts lacks when a command in it
// opens the existing host path. That is path or, when symlinks lead somewhere
// else, its real path. The result is empty when nothing is missing.
func MissingPath(mounts []runtime.ContainerMount, path string) string {
	visible := containerMounts(mounts)

	if !visible.contains(path) {
		return path
	}

	resolved, err := filepath.EvalSymlinks(path)
	if err == nil && !visible.contains(resolved) {
		return resolved
	}

	return ""
}
