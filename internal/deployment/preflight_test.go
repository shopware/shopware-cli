package deployment

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type previewBackend struct {
	Backend
	preview Preflight
	err     error
}

func (b previewBackend) DeploymentPreflight(context.Context, Deployment, PreflightAction) (Preflight, error) {
	return b.preview, b.err
}

type plainBackend struct {
	Backend
}

func TestResolvePreflightBackendFields(t *testing.T) {
	t.Parallel()

	expected := Preflight{
		ProjectDirectory: t.TempDir(),
		Targets: []PreflightTarget{
			{Fields: []PreflightField{
				{Label: "Cluster", Value: "production", Emphasis: PreflightEmphasisTitle},
				{Label: "Service", Value: "storefront\nworker"},
			}},
			{Fields: []PreflightField{{Label: "Cluster", Value: "staging"}}},
		},
	}
	backend := previewBackend{preview: expected}
	preview, ok, err := ResolvePreflight(t.Context(), backend, PreflightOptions{
		Action: PreflightRollout, Deployment: Deployment{Reference: "release"},
	})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, expected, preview)

	_, ok, err = ResolvePreflight(t.Context(), plainBackend{}, PreflightOptions{})
	require.NoError(t, err)
	assert.False(t, ok)

	failErr := errors.New("broken config")
	_, ok, err = ResolvePreflight(t.Context(), previewBackend{err: failErr}, PreflightOptions{})
	require.ErrorIs(t, err, failErr)
	assert.False(t, ok)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, ok, err = ResolvePreflight(ctx, backend, PreflightOptions{})
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, ok)
}
