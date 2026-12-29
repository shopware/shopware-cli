package extension

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/testhelper"
	"github.com/shopware/shopware-cli/internal/verifier"
)

func TestStartHintTellsHowToRunTheCommand(t *testing.T) {
	require.NoError(t, withStartHint(nil))

	other := errors.New("another failure")
	assert.Equal(t, other, withStartHint(other))

	problem := &verifier.OutsideReferenceError{File: "phpstan.neon", Path: "/shop/base.neon"}
	local := withStartHint(problem).Error()
	assert.Contains(t, local, "use --runtime local")
	assert.NotContains(t, local, "start the command")

	problem.StartDirectory, problem.ExtensionPath = "/shop", "custom/plugins/MyPlugin"
	start := withStartHint(problem).Error()
	assert.Contains(t, start, "start the command in /shop with the path custom/plugins/MyPlugin")
	assert.Contains(t, start, "--runtime local")
}

func TestCommandsStopWhenTheContainerLacksAReference(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	plugins := filepath.Join(project, "custom", "plugins")
	root := filepath.Join(plugins, "MyPlugin")
	testhelper.WriteFile(t, filepath.Join(plugins, "Library", "composer.json"), "{}")
	testhelper.WriteFile(t, filepath.Join(root, "composer.json"), `{"repositories": [{"type": "path", "url": "../*"}]}`)

	t.Setenv("HOME", t.TempDir())
	// Without the check the command would look for a container engine.
	t.Setenv("PATH", "")
	t.Chdir(root)

	for tool, command := range map[string]*cobra.Command{
		"phpstan": extensionValidateCmd,
		"rector":  extensionFixCmd,
	} {
		t.Run(command.Name(), func(t *testing.T) {
			command.SetContext(t.Context())
			require.NoError(t, command.ParseFlags([]string{"--runtime", "docker", "--only", tool}))
			t.Cleanup(func() {
				require.NoError(t, command.ParseFlags([]string{"--runtime", "local", "--only", ""}))
			})

			var problem *verifier.OutsideReferenceError
			require.ErrorAs(t, command.RunE(command, []string{"."}), &problem)
			assert.Equal(t, plugins, problem.StartDirectory)
			assert.Equal(t, "MyPlugin", problem.ExtensionPath)
		})
	}
}
