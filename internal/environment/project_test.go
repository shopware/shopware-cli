package environment

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/shop"
)

func TestRunTestsValidatesAllNamesBeforeProbing(t *testing.T) {
	p := &Project{
		Config: &shop.Config{
			Environments: map[string]*shop.EnvironmentConfig{"prod": sshEnv()},
		},
	}
	_, err := p.RunTests(t.Context(), []string{"prod", "typo"}, func(context.Context, *shop.EnvironmentSSHConfig) executor.SSHProbe {
		t.Fatal("unexpected SSH connection")
		return executor.SSHProbe{}
	}, nil)
	require.ErrorContains(t, err, "typo")
}

func TestCancelledProbePreservesLastResult(t *testing.T) {
	t.Setenv("SHOPWARE_CLI_CACHE_DIR", t.TempDir())
	env := sshEnv()
	p := &Project{
		Config: &shop.Config{
			Environments: map[string]*shop.EnvironmentConfig{"prod": env},
		},
		Store: OpenStore("config.yml"),
	}
	require.NoError(t, p.Store.Record(env, Result{
		Name:  "prod",
		Ready: true,
	}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := p.RunTests(ctx, p.Names(), func(context.Context, *shop.EnvironmentSSHConfig) executor.SSHProbe {
		cancel()
		return executor.SSHProbe{}
	}, nil)
	require.ErrorIs(t, err, context.Canceled)
	status, _, _ := p.Store.Lookup("prod", env)
	assert.True(t, status.Ready)
}
