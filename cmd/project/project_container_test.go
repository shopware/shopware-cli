package project

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/orchestration"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func TestMountHintNamesTheConfig(t *testing.T) {
	project := t.TempDir()

	require.NoError(t, withMountHint(t.Context(), project, nil))

	other := errors.New("another failure")
	assert.Equal(t, other, withMountHint(t.Context(), project, other))

	linked := &extension.LinkedExtensionsError{Extensions: []extension.LinkedExtension{{Name: "Linked", Path: "/plugins/Linked"}}}
	hint := withMountHint(t.Context(), project, linked).Error()
	assert.Contains(t, hint, "Linked is in /plugins/Linked")
	assert.Contains(t, hint, `"docker.additional_mounts" in .config/shopware-project.local.yml`)
	assert.Contains(t, hint, "--runtime local")

	mount := &orchestration.AdditionalMountError{Path: "/", Err: errors.New("name a more specific directory")}
	assert.Contains(t, withMountHint(t.Context(), project, mount).Error(), `"docker.additional_mounts"`)
}

func TestCommandsStopWhenTheContainerLacksAnExtension(t *testing.T) {
	project := projectWithLink(t, filepath.Join("custom", "plugins", "Linked"))

	for _, command := range []*cobra.Command{projectValidateCmd, projectFixCmd, projectFormatCmd} {
		t.Run(command.Name(), func(t *testing.T) {
			var problem *extension.LinkedExtensionsError
			require.ErrorAs(t, runWithDocker(t, command, project), &problem)
			assert.Equal(t, "Linked", problem.Extensions[0].Name)
		})
	}

	testhelper.WriteFile(t, filepath.Join(project, ".config", "shopware-project.yml"), "validation:\n  ignore_extensions:\n    - name: Linked\n")

	var problem *extension.LinkedExtensionsError
	assert.NotErrorAs(t, runWithDocker(t, projectValidateCmd, project), &problem)
}

func TestLocalOnlyLeavesOutLinkedPackages(t *testing.T) {
	project := projectWithLink(t, filepath.Join("vendor", "acme", "linked"))
	testhelper.WriteFile(t, filepath.Join(project, "composer.lock"), testhelper.ComposerLock(
		testhelper.LockPackage{Name: "acme/linked", Version: "1.0.0", Type: extension.ComposerTypePlugin},
	))

	var problem *extension.LinkedExtensionsError
	require.ErrorAs(t, runWithDocker(t, projectValidateCmd, project), &problem)

	require.NoError(t, projectValidateCmd.ParseFlags([]string{"--local-only"}))
	t.Cleanup(func() {
		require.NoError(t, projectValidateCmd.ParseFlags([]string{"--local-only=false"}))
	})

	assert.NotErrorAs(t, runWithDocker(t, projectValidateCmd, project), &problem)
}

// projectWithLink returns a project in which path is a symlink to a plugin
// outside of it.
func projectWithLink(t *testing.T, path string) string {
	t.Helper()

	project, target := t.TempDir(), filepath.Join(t.TempDir(), "Linked")
	composer := testhelper.PluginComposer("acme/linked", "1.0.0", `Acme\Linked`)
	testhelper.WriteFile(t, filepath.Join(target, "composer.json"), composer.String())

	link := filepath.Join(project, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink(target, link))

	return project
}

// runWithDocker runs command for project with --runtime docker. There is no
// Docker client, so a command that passes its check fails to start one.
func runWithDocker(t *testing.T, command *cobra.Command, project string) error {
	t.Helper()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "")

	command.SetContext(t.Context())
	require.NoError(t, command.ParseFlags([]string{"--runtime", orchestration.RuntimeDocker}))
	t.Cleanup(func() {
		require.NoError(t, command.ParseFlags([]string{"--runtime", ""}))
	})

	err := command.RunE(command, []string{project})
	require.Error(t, err)

	return err
}
