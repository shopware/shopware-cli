//go:build deployment

package project

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeploymentCommandsRegistered(t *testing.T) {
	assert.Contains(t, projectRootCmd.Commands(), projectDeploymentCmd)
	assert.Contains(t, projectDeploymentCmd.Commands(), projectDeploymentPackageCmd)
	assert.Contains(t, projectDeploymentCmd.Commands(), projectDeploymentCreateCmd)
	assert.Contains(t, projectDeploymentCmd.Commands(), projectDeploymentInitCmd)
	for _, name := range []string{"archive", "container"} {
		cmd, remaining, err := projectRootCmd.Find([]string{"deploy", "package", name})
		require.NoError(t, err)
		assert.Empty(t, remaining)
		assert.Equal(t, name, cmd.Name())
	}
	for _, cmd := range []*cobra.Command{
		projectDeploymentInitCmd,
		projectDeploymentCreateCmd,
		projectDeploymentPackageArchiveCmd,
		projectDeploymentPackageContainerCmd,
	} {
		assert.Equal(t, "true", cmd.Annotations[deploymentProjectDirArgAnnotation], "command %s must accept project directory arg", cmd.Name())
	}
	for _, cmd := range []*cobra.Command{
		projectDeploymentRolloutCmd,
		projectDeploymentRollbackCmd,
		projectDeploymentListCmd,
		projectDeploymentLogsCmd,
		projectDeploymentPruneCmd,
	} {
		assert.Empty(t, cmd.Annotations[deploymentProjectDirArgAnnotation], "command %s must not treat positional args as project directory", cmd.Name())
	}
}
