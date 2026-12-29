package extension

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func TestCheckLinkedExtensions(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	plugin := func(directory, name string) {
		composer := testhelper.PluginComposer("acme/"+name, "1.0.0", "Acme\\"+name)
		testhelper.WriteFile(t, filepath.Join(directory, "composer.json"), composer.String())
	}
	link := func(target, path string) {
		path = filepath.Join(project, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.Symlink(target, path))
	}

	plugin(filepath.Join(project, "custom", "plugins", "Inside"), "Inside")
	plugin(filepath.Join(outside, "Direct"), "Direct")
	plugin(filepath.Join(outside, "Static"), "Static")
	plugin(filepath.Join(outside, "Package"), "Package")
	testhelper.WriteFile(t, filepath.Join(outside, "notes", "README.md"), "no extension")

	link(filepath.Join(outside, "Direct"), "custom/plugins/Direct")
	link(filepath.Join(outside, "notes"), "custom/plugins/notes")
	link(filepath.Join(outside, "missing"), "custom/plugins/Missing")
	link(filepath.Join(outside, "Static"), "custom/static-plugins/Static")
	link("../../custom/static-plugins/Static", "vendor/acme/static")
	link(filepath.Join(outside, "Package"), "vendor/acme/package")
	testhelper.WriteFile(t, filepath.Join(project, "composer.lock"), testhelper.ComposerLock(
		testhelper.LockPackage{Name: "acme/static", Version: "1.0.0", Type: ComposerTypePlugin},
		testhelper.LockPackage{Name: "acme/package", Version: "1.0.0", Type: ComposerTypePlugin},
	))

	direct := LinkedExtension{Name: "Direct", Path: filepath.Join(outside, "Direct")}
	static := LinkedExtension{Name: "Static", Path: filepath.Join(outside, "Static")}
	composer := LinkedExtension{Name: "Package", Path: filepath.Join(outside, "Package")}

	// The container has the project and nothing else.
	missing := func(path string) string {
		resolved, err := filepath.EvalSymlinks(path)
		require.NoError(t, err)

		if system.IsWithin(project, resolved) {
			return ""
		}

		return resolved
	}

	for name, tc := range map[string]struct {
		options  LinkedExtensionsOptions
		expected []LinkedExtension
	}{
		"all":        {expected: []LinkedExtension{direct, static, composer}},
		"only local": {options: LinkedExtensionsOptions{OnlyLocal: true}, expected: []LinkedExtension{direct, static}},
		"ignored":    {options: LinkedExtensionsOptions{Ignored: []string{"Direct", "Package"}}, expected: []LinkedExtension{static}},
	} {
		t.Run(name, func(t *testing.T) {
			var problem *LinkedExtensionsError
			require.ErrorAs(t, CheckLinkedExtensions(t.Context(), project, tc.options, missing), &problem)
			assert.ElementsMatch(t, tc.expected, problem.Extensions)

			for _, ext := range tc.expected {
				assert.Contains(t, problem.Error(), ext.Name+" is in "+ext.Path)
			}
		})
	}

	everything := func(string) string { return "" }
	require.NoError(t, CheckLinkedExtensions(t.Context(), project, LinkedExtensionsOptions{}, everything))
}
