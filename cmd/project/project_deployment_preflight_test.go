//go:build deployment

package project

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/deployment"
)

type preflightFakeBackend struct {
	deploymentTestBackend
	preview deployment.Preflight
	err     error
}

func (b preflightFakeBackend) DeploymentPreflight(context.Context, deployment.Deployment, deployment.PreflightAction) (deployment.Preflight, error) {
	return b.preview, b.err
}

func TestWriteDeploymentPreflightRendersFieldsAndQuotesControlChars(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	cwd, err := os.Getwd()
	require.NoError(t, err)

	backend := preflightFakeBackend{preview: deployment.Preflight{
		ProjectDirectory: root,
		ConfigPath:       root + "/.config/shopware-project.yml",
		ArchivePath:      root + "/.shopware-cli/deployments/release.tar.gz",
		Targets: []deployment.PreflightTarget{
			{Fields: []deployment.PreflightField{
				{Label: "Cluster", Value: "production", Emphasis: deployment.PreflightEmphasisTitle},
				{Label: "Active path", Value: "/srv/shop/live", Emphasis: deployment.PreflightEmphasisBold},
				{Label: "Service", Value: "storefront\nworker"},
			}},
		},
	}}

	var output bytes.Buffer
	require.NoError(t, writeDeploymentPreflight(t.Context(), backend, deployment.PreflightOptions{
		Action:     deployment.PreflightRollout,
		Deployment: deployment.Deployment{Reference: "release"},
	}, &output))
	assert.Contains(t, output.String(), cwd)
	assert.Contains(t, output.String(), "Environment: local")
	assert.Contains(t, output.String(), "Cluster: production")
	assert.Contains(t, output.String(), "Active path: /srv/shop/live")
	assert.Contains(t, output.String(), "Service: \"storefront\\nworker\"")

	// Write failure and cancellation propagate cleanly.
	writeErr := errors.New("closed output")
	require.ErrorIs(t, writeDeploymentPreflight(t.Context(), backend, deployment.PreflightOptions{
		Action:     deployment.PreflightRollout,
		Deployment: deployment.Deployment{Reference: "release"},
	}, deploymentErrorWriter{err: writeErr}), writeErr)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	output.Reset()
	require.ErrorIs(t, writeDeploymentPreflight(ctx, backend, deployment.PreflightOptions{}, &output), context.Canceled)
	assert.Empty(t, output.String())
}
