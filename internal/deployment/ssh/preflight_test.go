package ssh

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func preflightBackend(t *testing.T) *SSH {
	t.Helper()
	root := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(root, ".shopware-cli/deployments/release.tar.gz"), "archive")
	remote := filepath.Join(t.TempDir(), "not-created", "live")
	backend, err := New(root, filepath.Join(root, ".config/shopware-project.yml"), &shop.Config{}, &shop.EnvironmentConfig{
		Type: "ssh",
		AdminApi: &shop.ConfigAdminApi{
			ClientSecret: "never-print-client-secret",
			Password:     "never-print-admin-password",
		},
		SSH: &shop.EnvironmentSSHConfig{
			Host: "production-alias", User: "deploy", Port: 2222, Directory: remote,
			IdentityFile: "/private/identity-key",
		},
	})
	require.NoError(t, err)
	// A preview must not resolve binaries, open SSH or prepare the target.
	t.Setenv("PATH", t.TempDir())
	return backend.(*SSH)
}

func TestSSHDeploymentPreflightResolvesLocalPaths(t *testing.T) {
	s := preflightBackend(t)
	cwd := filepath.Join(s.root, "subdirectory")
	require.NoError(t, os.Mkdir(cwd, 0o755))
	t.Chdir(cwd)
	s.configPath = "../custom-project.yml"
	for _, reference := range []string{"release", "../.shopware-cli/deployments/release.tar.gz"} {
		preview, err := s.DeploymentPreflight(t.Context(), deployment.Deployment{Reference: reference}, deployment.PreflightRollout)
		require.NoError(t, err)
		assert.Equal(t, s.root, preview.ProjectDirectory)
		assert.Equal(t, filepath.Join(s.root, "custom-project.yml"), preview.ConfigPath)
		assert.Equal(t, filepath.Join(s.root, ".shopware-cli/deployments/release.tar.gz"), preview.ArchivePath)
		assert.Equal(t, []deployment.PreflightTarget{{
			Fields: []deployment.PreflightField{
				{Label: "SSH host", Value: "production-alias", Emphasis: deployment.PreflightEmphasisTitle},
				{Label: "SSH user", Value: "deploy"},
				{Label: "SSH port", Value: "2222"},
				{Label: "Active path", Value: s.directory, Emphasis: deployment.PreflightEmphasisBold},
				{Label: "Deployment root", Value: filepath.Dir(s.directory)},
				{Label: "Role", Value: "Deployment Helper host"},
			},
		}}, preview.Targets)
	}
	assert.NoDirExists(t, filepath.Dir(s.directory))
}

func TestSSHDeploymentPreflightRollbackNeedsNoLocalArchive(t *testing.T) {
	s := preflightBackend(t)
	require.NoError(t, os.RemoveAll(filepath.Join(s.root, ".shopware-cli")))
	preview, err := s.DeploymentPreflight(t.Context(), deployment.Deployment{Reference: "retained-release"}, deployment.PreflightRollback)
	require.NoError(t, err)
	assert.Empty(t, preview.ArchivePath)
	require.Len(t, preview.Targets, 1)
	assert.NotContains(t, preview.Targets[0].Fields, deployment.PreflightField{Label: "Role", Value: "Deployment Helper host"})
	_, err = s.DeploymentPreflight(t.Context(), deployment.Deployment{Reference: "../retained-release"}, deployment.PreflightRollback)
	require.Error(t, err)
	assert.NoDirExists(t, filepath.Dir(s.directory))
}

func TestSSHDeploymentPreflightShowsInheritedGroupTargets(t *testing.T) {
	s := preflightBackend(t)
	config := &shop.EnvironmentSSHConfig{
		User:          "deploy",
		Port:          2222,
		Directory:     "/srv/shop/live",
		MigrationHost: "web-b",
		BecomeUser:    "shop",
		HTTPUser:      "www-data",
		Hosts: map[string]*shop.EnvironmentSSHHostConfig{
			"web-b": {Host: "second"},
			"web-a": {
				Host:      "first",
				User:      "release",
				Port:      2200,
				Directory: "/srv/other/shop",
			},
		},
	}
	backend, err := New(s.root, s.configPath, s.config, &shop.EnvironmentConfig{
		Type: "ssh",
		SSH:  config,
	})
	require.NoError(t, err)
	preview, err := backend.(deployment.PreflightProvider).DeploymentPreflight(t.Context(), deployment.Deployment{Reference: "release"}, deployment.PreflightRollout)
	require.NoError(t, err)
	assert.Equal(t, []deployment.PreflightTarget{
		{Fields: []deployment.PreflightField{
			{
				Label:    "SSH target",
				Value:    "web-a",
				Emphasis: deployment.PreflightEmphasisTitle,
			},
			{
				Label:    "SSH host",
				Value:    "first",
				Emphasis: deployment.PreflightEmphasisTitle,
			},
			{
				Label: "SSH user",
				Value: "release",
			},
			{
				Label: "SSH port",
				Value: "2200",
			},
			{
				Label:    "Active path",
				Value:    "/srv/other/shop",
				Emphasis: deployment.PreflightEmphasisBold,
			},
			{
				Label: "Deployment root",
				Value: "/srv/other",
			},
			{
				Label: "Deployment user",
				Value: "shop",
			},
			{
				Label: "PHP runtime user",
				Value: "www-data",
			},
		}},
		{Fields: []deployment.PreflightField{
			{
				Label:    "SSH target",
				Value:    "web-b",
				Emphasis: deployment.PreflightEmphasisTitle,
			},
			{
				Label:    "SSH host",
				Value:    "second",
				Emphasis: deployment.PreflightEmphasisTitle,
			},
			{
				Label: "SSH user",
				Value: "deploy",
			},
			{
				Label: "SSH port",
				Value: "2222",
			},
			{
				Label:    "Active path",
				Value:    "/srv/shop/live",
				Emphasis: deployment.PreflightEmphasisBold,
			},
			{
				Label: "Deployment root",
				Value: "/srv/shop",
			},
			{
				Label: "Deployment user",
				Value: "shop",
			},
			{
				Label: "PHP runtime user",
				Value: "www-data",
			},
			{
				Label: "Role",
				Value: "Deployment Helper host",
			},
		}},
	}, preview.Targets)

	preview, err = backend.(deployment.PreflightProvider).DeploymentPreflight(t.Context(), deployment.Deployment{Reference: "release"}, deployment.PreflightRollback)
	require.NoError(t, err)
	for _, target := range preview.Targets {
		assert.NotContains(t, target.Fields, deployment.PreflightField{Label: "Role", Value: "Deployment Helper host"})
	}

	// A single named target must retain its name even without a group backend.
	delete(config.Hosts, "web-a")
	backend, err = New(s.root, s.configPath, s.config, &shop.EnvironmentConfig{Type: "ssh", SSH: config})
	require.NoError(t, err)
	preview, err = backend.(deployment.PreflightProvider).DeploymentPreflight(t.Context(), deployment.Deployment{Reference: "release"}, deployment.PreflightRollout)
	require.NoError(t, err)
	require.Len(t, preview.Targets, 1)
	assert.Contains(t, preview.Targets[0].Fields, deployment.PreflightField{Label: "SSH target", Value: "web-b", Emphasis: deployment.PreflightEmphasisTitle})
}

func TestResolveDeploymentPreflightOmitsSecretsAndAppliesDefaults(t *testing.T) {
	s := preflightBackend(t)
	preview, ok, err := deployment.ResolvePreflight(t.Context(), s, deployment.PreflightOptions{
		Action: deployment.PreflightRollout, Environment: "production", Deployment: deployment.Deployment{Reference: "release"},
	})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, filepath.Join(s.root, ".shopware-cli/deployments/release.tar.gz"), preview.ArchivePath)
	for _, target := range preview.Targets {
		for _, field := range target.Fields {
			for _, secret := range []string{"never-print-client-secret", "never-print-admin-password", "/private/identity-key"} {
				assert.NotContains(t, field.Value, secret)
			}
		}
	}
	assert.NoDirExists(t, filepath.Dir(s.directory))

	s.env.SSH.User = ""
	s.env.SSH.Port = 0
	preview, ok, err = deployment.ResolvePreflight(t.Context(), s, deployment.PreflightOptions{
		Action: deployment.PreflightRollback, Deployment: deployment.Deployment{Reference: "retained"},
	})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, preview.ArchivePath)
	assert.Contains(t, preview.Targets[0].Fields, deployment.PreflightField{Label: "SSH user", Value: "SSH config/default"})
	assert.Contains(t, preview.Targets[0].Fields, deployment.PreflightField{Label: "SSH port", Value: "SSH config/default"})
	assert.NotContains(t, preview.Targets[0].Fields, deployment.PreflightField{Label: "Role", Value: "Deployment Helper host"})
}

func TestDeploymentPreflightRejectsInvalidInputs(t *testing.T) {
	for _, scenario := range []string{"missing archive", "archive directory", "invalid layout", "invalid shared paths", "invalid action"} {
		t.Run(scenario, func(t *testing.T) {
			s := preflightBackend(t)
			options := deployment.PreflightOptions{Action: deployment.PreflightRollout, Deployment: deployment.Deployment{Reference: "release"}}
			switch scenario {
			case "missing archive":
				options.Deployment.Reference = "missing"
			case "archive directory":
				options.Deployment.Reference = t.TempDir()
			case "invalid layout":
				s.directory = "relative/live"
			case "invalid shared paths":
				s.env.SSH.Shared = &shop.EnvironmentSSHSharedConfig{Files: new([]string{"../outside"})}
			case "invalid action":
				options.Action = "unknown"
			}
			_, _, err := deployment.ResolvePreflight(t.Context(), s, options)
			require.Error(t, err)
		})
	}
}

func TestDeploymentPreflightRequiresEveryHost(t *testing.T) {
	s := preflightBackend(t)
	backend, err := New(s.root, s.configPath, s.config, &shop.EnvironmentConfig{
		Type: "ssh",
		SSH: &shop.EnvironmentSSHConfig{
			MigrationHost: "a",
			Hosts: map[string]*shop.EnvironmentSSHHostConfig{
				"a": {Host: "first", Directory: "/srv/shop/live"},
				"b": {Host: "second", Directory: "relative/live"},
			},
		},
	})
	require.NoError(t, err)
	preview, _, err := deployment.ResolvePreflight(t.Context(), backend, deployment.PreflightOptions{
		Action: deployment.PreflightRollout, Deployment: deployment.Deployment{Reference: "release"},
	})
	require.Error(t, err)
	assert.Empty(t, preview.Targets, "do not return a partial set of targets")
}

func TestDeploymentPreflightCancellation(t *testing.T) {
	s := preflightBackend(t)
	options := deployment.PreflightOptions{Action: deployment.PreflightRollout, Deployment: deployment.Deployment{Reference: "release"}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := deployment.ResolvePreflight(ctx, s, options)
	require.ErrorIs(t, err, context.Canceled)
	assert.NoDirExists(t, filepath.Dir(s.directory))
}
