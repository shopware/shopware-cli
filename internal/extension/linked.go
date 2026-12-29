package extension

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// LinkedExtensionsError reports extensions of a project whose files are
// outside of it and that a container does not have.
type LinkedExtensionsError struct {
	Extensions []LinkedExtension
}

// LinkedExtension is an extension that a symlink takes into a project.
type LinkedExtension struct {
	Name string
	// Path is the directory with its files that the container lacks.
	Path string
}

func (e *LinkedExtensionsError) Error() string {
	locations := make([]string, 0, len(e.Extensions))
	for _, ext := range e.Extensions {
		locations = append(locations, fmt.Sprintf("%s is in %s", ext.Name, ext.Path))
	}

	return "cannot find extensions outside the project in a container, " + strings.Join(locations, ", ")
}

// LinkedExtensionsOptions selects the extensions CheckLinkedExtensions looks
// at.
type LinkedExtensionsOptions struct {
	// Ignored are names of extensions the command leaves out.
	Ignored []string
	// OnlyLocal leaves out extensions that are installed through Composer.
	OnlyLocal bool
}

// CheckLinkedExtensions returns a LinkedExtensionsError when extensions of the
// project have files that a container does not have. A command in the container
// would skip them and still succeed. The function missing returns the path the
// container lacks to open a host path, or an empty string. Extensions that
// cannot be loaded are left out, because a run on the host skips them too.
func CheckLinkedExtensions(
	ctx context.Context,
	project string,
	options LinkedExtensionsOptions,
	missing func(path string) string,
) error {
	extensions, _ := FindExtensionsFromProject(ctx, project, options.OnlyLocal)
	if err := ctx.Err(); err != nil {
		return err
	}

	var linked []LinkedExtension

	for _, ext := range extensions {
		name, err := ext.GetName()
		if err != nil || slices.Contains(options.Ignored, name) {
			continue
		}

		if path := missing(ext.GetPath()); path != "" {
			linked = append(linked, LinkedExtension{Name: name, Path: path})
		}
	}

	if len(linked) == 0 {
		return nil
	}

	return &LinkedExtensionsError{Extensions: linked}
}
