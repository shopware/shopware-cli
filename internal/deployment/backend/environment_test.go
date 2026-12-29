package backend

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func TestAvailableEnvironments(t *testing.T) {
	t.Parallel()

	cfg := &shop.Config{Environments: map[string]*shop.EnvironmentConfig{
		"staging": {Type: "ssh"}, "production": {Type: "ssh"},
		"local": {Type: "local"}, "docker": {Type: "docker"},
		"implicit-local": {}, "unknown": {Type: "unknown"}, "empty": nil,
	}}
	names, err := availableEnvironments(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, []string{"production", "staging"}, names)
}

func TestAvailableEnvironmentsFiltersByTypeInsteadOfName(t *testing.T) {
	t.Parallel()

	names, err := availableEnvironments(t.Context(), &shop.Config{Environments: map[string]*shop.EnvironmentConfig{
		"local": {Type: "ssh"}, "production": {Type: "docker"},
	}})
	require.NoError(t, err)
	assert.Equal(t, []string{"local"}, names)
}

func TestAvailableEnvironmentsWithoutChoices(t *testing.T) {
	t.Parallel()

	_, err := availableEnvironments(t.Context(), &shop.Config{Environments: map[string]*shop.EnvironmentConfig{
		"local": {Type: "local"}, "docker": {Type: "docker"},
	}})
	require.Error(t, err)
}

func TestAvailableEnvironmentsCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := availableEnvironments(ctx, &shop.Config{})
	require.ErrorIs(t, err, context.Canceled)
	_, err = AvailableEnvironments(ctx, t.TempDir(), "")
	require.ErrorIs(t, err, context.Canceled)
}

func TestAvailableEnvironmentsConfigErrors(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "custom.yml")
	for _, contents := range []string{"", "environments: [invalid"} {
		testhelper.WriteFile(t, path, contents)
		_, err := AvailableEnvironments(t.Context(), root, path)
		require.Error(t, err)
	}
	_, err := AvailableEnvironments(t.Context(), root, filepath.Join(root, "missing.yml"))
	require.Error(t, err)
}
