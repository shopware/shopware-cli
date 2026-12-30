//go:build deployment

package project

import (
	"context"
	"errors"
	"io"
	"testing"

	"charm.land/huh/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/system"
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
}

func TestSelectDeploymentEnvironment(t *testing.T) {
	_, err := selectDeploymentEnvironment(system.WithInteraction(t.Context(), false), t.TempDir(), "", nil, io.Discard)
	require.ErrorContains(t, err, "--env")

	selected, err := pickDeploymentEnvironment(t.Context(), []string{"production", "staging"}, func(names []string) (string, error) {
		assert.Equal(t, []string{"production", "staging"}, names)
		return names[1], nil
	})
	require.NoError(t, err)
	assert.Equal(t, "staging", selected)

	for _, pickErr := range []error{huh.ErrUserAborted, errors.New("terminal unavailable")} {
		selected, err := pickDeploymentEnvironment(t.Context(), []string{"production"}, func([]string) (string, error) {
			return "production", pickErr
		})
		require.ErrorIs(t, err, pickErr)
		assert.Empty(t, selected)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = pickDeploymentEnvironment(ctx, []string{"production"}, func([]string) (string, error) {
		t.Fatal("must not prompt after cancellation")
		return "", nil
	})
	require.ErrorIs(t, err, context.Canceled)
}
