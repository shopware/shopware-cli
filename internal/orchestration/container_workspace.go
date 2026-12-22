package orchestration

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/system"
)

// WorkspaceContainerOptions extends DefaultContainerOptions for a command
// that works on source, the directory of a project or an extension. Source
// and the working directory are mounted. On Linux the command runs as the
// calling user, so files it writes do not belong to root.
func WorkspaceContainerOptions(ctx context.Context, phpVersion, source, directory string) (runtime.ContainerOptions, error) {
	options, err := DefaultContainerOptions(ctx, phpVersion)
	if err != nil {
		return runtime.ContainerOptions{}, err
	}

	mounts, err := workspaceMounts(source, directory)
	if err != nil {
		return runtime.ContainerOptions{}, err
	}

	options.Mounts = append(options.Mounts, mounts...)
	options.User = system.ProjectUserSpec(source)

	return options, nil
}

// imagePaths are directories the CLI image brings itself. Mounting the host
// directory over them breaks the container or the tools in it.
var imagePaths = []string{"/", "/tmp", "/etc", "/usr", "/opt"}

// workspaceMounts returns the mounts of the source and the working directory.
// Both keep their host path, so path arguments and paths in the output stay
// valid. A symlinked path is also mounted at its real path. A working
// directory outside the source is read-only. In one of imagePaths a command
// sees the directory of the image instead of the one of the host.
func workspaceMounts(source, directory string) ([]runtime.ContainerMount, error) {
	var mounts []runtime.ContainerMount

	add := func(path string, readOnly bool) (string, error) {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", fmt.Errorf("cannot find path: %w", err)
		}

		for _, target := range []string{resolved, path} {
			// Only a working directory outside the source is read-only. The
			// source itself is always mounted.
			if readOnly && slices.Contains(imagePaths, target) {
				continue
			}

			if !slices.ContainsFunc(mounts, func(mount runtime.ContainerMount) bool { return mount.Target == target }) {
				mounts = append(mounts, runtime.ContainerMount{Source: resolved, Target: target, ReadOnly: readOnly})
			}
		}

		return resolved, nil
	}

	resolvedSource, err := add(source, false)
	if err != nil {
		return nil, err
	}

	resolvedDirectory, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, fmt.Errorf("cannot find path: %w", err)
	}

	inSource := resolvedDirectory == resolvedSource || strings.HasPrefix(resolvedDirectory, resolvedSource+string(filepath.Separator))
	if _, err := add(directory, !inSource); err != nil {
		return nil, err
	}

	return mounts, nil
}
