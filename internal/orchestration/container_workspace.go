package orchestration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/system"
)

// WorkspaceContainerOptions extends DefaultContainerOptions for a command
// that works on source, the directory of a project or an extension. Source
// and the working directory are mounted, and so are the additional host paths
// the user configured. On Linux the command runs as the calling user, so files
// it writes do not belong to root.
func WorkspaceContainerOptions(
	ctx context.Context,
	phpVersion string,
	source string,
	directory string,
	additional []string,
) (runtime.ContainerOptions, error) {
	options, err := DefaultContainerOptions(ctx, phpVersion)
	if err != nil {
		return runtime.ContainerOptions{}, err
	}

	mounts, err := workspaceMounts(source, directory, additional)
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

// workspaceMounts returns the mounts of the source, the additional paths and
// the working directory. All keep their host path, so path arguments, symlinks
// and paths in the output stay valid.
func workspaceMounts(source, directory string, additional []string) (containerMounts, error) {
	var mounts containerMounts

	if err := mounts.add(source); err != nil {
		return nil, err
	}

	for _, path := range additional {
		if err := checkAdditionalMount(path); err != nil {
			return nil, err
		}

		if err := mounts.add(path); err != nil {
			return nil, err
		}
	}

	if err := mounts.addWorkingDirectory(directory); err != nil {
		return nil, err
	}

	return mounts, nil
}

// AdditionalMountError reports an additional host path that cannot be mounted.
type AdditionalMountError struct {
	Path string
	Err  error
}

func (e *AdditionalMountError) Error() string {
	return fmt.Sprintf("cannot mount %s into a container: %s", e.Path, e.Err)
}

func (e *AdditionalMountError) Unwrap() error {
	return e.Err
}

// checkAdditionalMount returns an AdditionalMountError for a path that does
// not exist or that canMount refuses.
func checkAdditionalMount(path string) error {
	if _, err := os.Stat(path); err != nil {
		return &AdditionalMountError{Path: path, Err: err}
	}

	if !canMount(path) {
		return &AdditionalMountError{Path: path, Err: errors.New("name a more specific directory")}
	}

	return nil
}

// StartDirectory returns the closest directory that contains source and all
// paths, also after following their symlinks. A container has them when a
// command starts from there, because it sees the working directory. The result
// is false when that directory cannot be mounted. Source and paths are
// absolute.
func StartDirectory(source string, paths []string) (string, bool) {
	directory := source

	for _, path := range paths {
		// The source is always mounted, wherever its own symlinks lead.
		if containsPath(source, path) {
			continue
		}

		for !containsPath(directory, path) {
			directory = filepath.Dir(directory)
		}
	}

	return directory, canMount(directory)
}

// containsPath reports whether path is in directory and stays there after
// following symlinks.
func containsPath(directory, path string) bool {
	return system.IsWithin(directory, path) && system.IsWithin(realPath(directory), realPath(path))
}

// realPath follows the symlinks of path. A path that does not exist is
// returned unchanged.
func realPath(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}

	return resolved
}

// canMount reports whether the host directory may be mounted into a container.
// The directories of the image and every directory that contains the whole
// home directory are refused.
func canMount(directory string) bool {
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return false
	}

	if slices.Contains(imagePaths, directory) || slices.Contains(imagePaths, resolved) {
		return false
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}

	resolvedHome, err := filepath.EvalSymlinks(home)

	return err != nil || !system.IsWithin(resolved, resolvedHome)
}
