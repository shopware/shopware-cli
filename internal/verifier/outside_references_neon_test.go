package verifier

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/shopware/shopware-cli/internal/testhelper"
)

func TestPathsInNeon(t *testing.T) {
	const content = `includes:
    - ../base.neon
    - phpstan.neon.dist
    - %rootDir%/../rules.neon
    # - ../commented.neon
parameters:
    level: 5 # see ../trailing.neon
    tmpDir: ../cache
    excludePaths:
        - ../optional (?)
        - ../vendor/*
    bootstrapFiles:
        - '../quoted.php'
    scanDirectories: [../first, ./../second]
`

	file := filepath.Join(t.TempDir(), "phpstan.neon")
	testhelper.WriteFile(t, file, content)

	expected := []string{"../base.neon", "phpstan.neon.dist", "../quoted.php", "../first", "./../second"}
	assert.Equal(t, expected, pathsInNeon(file))
}

func TestNeonReferencesFollowIncludes(t *testing.T) {
	root := t.TempDir()
	file := func(name string) string { return filepath.Join(root, name) }

	testhelper.WriteFile(t, file("plugin/phpstan.neon"), "includes:\n    - phpstan.neon.dist\n    - ../missing.neon\n")
	testhelper.WriteFile(t, file("plugin/phpstan.neon.dist"), "includes:\n    - phpstan.neon\n    - ../shared/base.neon\n")
	testhelper.WriteFile(t, file("shared/base.neon"), "parameters:\n    bootstrapFiles: [../boot.php]\n")
	testhelper.WriteFile(t, file("boot.php"), "")

	assert.Equal(t, []toolReference{
		{file: file("plugin/phpstan.neon"), path: file("plugin/phpstan.neon")},
		{file: file("plugin/phpstan.neon"), path: file("plugin/phpstan.neon.dist")},
		{file: file("plugin/phpstan.neon.dist"), path: file("shared/base.neon")},
		{file: file("shared/base.neon"), path: file("boot.php")},
	}, findNeonReferences(file("plugin/phpstan.neon")))
}
