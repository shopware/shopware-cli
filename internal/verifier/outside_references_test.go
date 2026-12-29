package verifier

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

// referencedExtension returns a project with an extension and with the files
// that the configs in these tests refer to.
func referencedExtension(t *testing.T) (project, root string) {
	t.Helper()

	project, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	root = filepath.Join(project, "custom", "plugins", "MyPlugin")
	testhelper.WriteFile(t, filepath.Join(project, "shared", "base.neon"), "")
	testhelper.WriteFile(t, filepath.Join(project, "packages", "lib", "composer.json"), "{}")
	testhelper.WriteFile(t, filepath.Join(root, "composer.json"), "{}")

	return project, root
}

// checkOnlyMounted checks the extension for a container that has nothing else.
func checkOnlyMounted(t *testing.T, root, tool string) *OutsideReferenceError {
	t.Helper()

	err := CheckOutsideReferences(root, []string{tool}, func(path string) string {
		resolved, err := filepath.EvalSymlinks(path)
		require.NoError(t, err)

		if system.IsWithin(root, resolved) {
			return ""
		}

		return resolved
	})
	if err == nil {
		return nil
	}

	var problem *OutsideReferenceError
	require.ErrorAs(t, err, &problem)

	return problem
}

func TestCheckOutsideReferences(t *testing.T) {
	const include = "includes:\n    - ../../../shared/base.neon\n"
	const library = `{"repositories": [{"type": "path", "url": "../../../packages/lib"}]}`

	for name, tc := range map[string]struct {
		tool     string
		file     string
		content  string
		expected string
	}{
		"PHPStan config":                     {tool: "phpstan", file: "phpstan.neon.dist", content: include, expected: "shared/base.neon"},
		"PHPStan config of an unused tool":   {tool: "eslint", file: "phpstan.neon.dist", content: include},
		"missing file":                       {tool: "phpstan", file: "phpstan.neon", content: "includes: [../../../missing.neon]"},
		"file in the extension":              {tool: "phpstan", file: "phpstan.neon", content: "includes: [../MyPlugin/composer.json]"},
		"path repository for PHPStan":        {tool: "phpstan", file: "composer.json", content: library, expected: "packages/lib"},
		"path repository for Rector":         {tool: "rector", file: "composer.json", content: library, expected: "packages/lib"},
		"path repository of an unused tool":  {tool: "prettier", file: "composer.json", content: library},
		"repository of another type":         {tool: "phpstan", file: "composer.json", content: `{"repositories": [{"type": "vcs", "url": "../../../packages/lib"}]}`},
		"named path repository with pattern": {tool: "phpstan", file: "composer.json", content: `{"repositories": {"local": {"type": "path", "url": "../../../packages/*"}, "packagist.org": false}}`, expected: "packages"},
	} {
		t.Run(name, func(t *testing.T) {
			project, root := referencedExtension(t)
			testhelper.WriteFile(t, filepath.Join(root, tc.file), tc.content)

			var expected *OutsideReferenceError
			if tc.expected != "" {
				expected = &OutsideReferenceError{
					File:           tc.file,
					Path:           filepath.Join(project, tc.expected),
					StartDirectory: project,
					ExtensionPath:  filepath.Join("custom", "plugins", "MyPlugin"),
				}
			}

			assert.Equal(t, expected, checkOnlyMounted(t, root, tc.tool))
		})
	}
}

func TestSymlinkedToolConfigIsAnOutsideReference(t *testing.T) {
	for tool, file := range map[string]string{
		"phpstan":      "phpstan.neon",
		"rector":       "rector.php",
		"php-cs-fixer": ".php-cs-fixer.dist.php",
	} {
		t.Run(tool, func(t *testing.T) {
			project, root := referencedExtension(t)
			testhelper.WriteFile(t, filepath.Join(project, file), "")
			require.NoError(t, os.Symlink(filepath.Join("..", "..", "..", file), filepath.Join(root, file)))

			problem := checkOnlyMounted(t, root, tool)

			require.NotNil(t, problem)
			assert.Equal(t, file, problem.File)
			assert.Equal(t, filepath.Join(project, file), problem.Path)
			assert.Equal(t, project, problem.StartDirectory)
		})
	}
}

func TestNoStartDirectoryThatCannotBeMounted(t *testing.T) {
	project, root := referencedExtension(t)
	testhelper.WriteFile(t, filepath.Join(root, "phpstan.neon"), "includes: [../../../shared/base.neon]")
	t.Setenv("HOME", project)

	problem := checkOnlyMounted(t, root, "phpstan")

	require.NotNil(t, problem)
	assert.Empty(t, problem.StartDirectory)
	assert.Empty(t, problem.ExtensionPath)
}
