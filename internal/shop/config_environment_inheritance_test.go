package shop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnvironmentWritesRespectYAMLMerges(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		remove        bool
	}{
		{"inherited collection", "<<: {environments: {local: {type: local}}}\n", false},
		{"inherited name at root", "<<: {environments: {staging: {type: local}}}\n", false},
		{"inherited name in collection", "environments: {<<: {staging: {type: local}}}\n", false},
		{"shadowed definition", "environments:\n  <<: {staging: {type: local}}\n  staging: {type: docker}\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "project.yml")
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o644))
			_, err := ReadConfig(t.Context(), path, false)
			require.NoError(t, err)
			if tc.remove {
				err = RemoveEnvironment(path, "staging")
			} else {
				err = AddEnvironment(path, "staging", &EnvironmentConfig{
					Type: "docker",
				})
			}
			require.Error(t, err)
			assert.Equal(t, tc.content, readFile(t, path))
		})
	}
}

func TestEnvironmentWritesRespectExternalMappings(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		local         bool
	}{
		{"included merge", "<<: {environments: {staging: {type: local}}}\n", false},
		{"included alias", "defaults: &targets {staging: {type: local}}\nenvironments: *targets\n", false},
		{"local merge", "<<: {environments: {staging: {type: local}}}\n", true},
		{"reset with replacement", "environments:\n  staging: !reset {type: local}\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path, inc := filepath.Join(dir, "project.yml"), filepath.Join(dir, "base.yml")
			source := inc
			if tc.local {
				source = LocalConfigFileName(inc)
				require.NoError(t, os.WriteFile(inc, []byte("environments: {}\n"), 0o644))
			}
			require.NoError(t, os.WriteFile(source, []byte(tc.content), 0o644))
			content := "include: [" + inc + "]\n"
			require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
			cfg, err := ReadConfig(t.Context(), path, false)
			require.NoError(t, err)
			require.Contains(t, cfg.Environments, "staging")
			assert.ErrorContains(t, AddEnvironment(path, "staging", &EnvironmentConfig{
				Type: "docker",
			}), source)
			assert.Equal(t, content, readFile(t, path))
			content += "environments:\n  staging: {type: docker}\n"
			require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
			assert.ErrorContains(t, RemoveEnvironment(path, "staging"), source)
			assert.Equal(t, content, readFile(t, path))
		})
	}
}

func TestAddEnvironmentRejectsInvalidCachetool(t *testing.T) {
	invalid := &EnvironmentSSHCachetoolConfig{
		Adapter: "invalid",
	}
	shared := sshEnvironment("shop.example.com", "/srv/shop")
	shared.SSH.Cachetool = invalid
	group := &EnvironmentConfig{
		Type: "ssh",
		SSH: &EnvironmentSSHConfig{
			Directory: "/srv/shop",
			Hosts: map[string]*EnvironmentSSHHostConfig{
				"web": {
					Host:      "shop.example.com",
					Cachetool: invalid,
				},
			},
		},
	}
	for name, env := range map[string]*EnvironmentConfig{
		"shared": shared,
		"host":   group,
		"local": {
			Type: "local",
			SSH:  shared.SSH,
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeEnvironmentsFixture(t)
			require.ErrorContains(t, AddEnvironment(path, "preprod", env), "ssh.cachetool.adapter")
			assert.Equal(t, environmentsFixture, readFile(t, path))
		})
	}
}

func TestEnvironmentWritesPreserveUnrelatedInheritedNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project.yml")
	const content = "defaults: &targets {local: {type: local}}\nenvironments:\n  <<: *targets\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, AddEnvironment(path, "staging", &EnvironmentConfig{
		Type: "docker",
	}))
	cfg, err := ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	require.Contains(t, cfg.Environments, "local")
	require.Contains(t, cfg.Environments, "staging")
	require.NoError(t, RemoveEnvironment(path, "staging"))
	cfg, err = ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	assert.Contains(t, cfg.Environments, "local")
	assert.NotContains(t, cfg.Environments, "staging")
}

func TestEnvironmentWritesRespectResetInclude(t *testing.T) {
	dir := t.TempDir()
	path, inc := filepath.Join(dir, "project.yml"), filepath.Join(dir, "base.yml")
	const content = "include: [missing.yml]\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, os.WriteFile(LocalConfigFileName(path), []byte("include: !reset ["+inc+"]\n"), 0o644))
	require.NoError(t, os.WriteFile(inc, []byte("environments: {staging: {type: local}}\n"), 0o644))
	cfg, err := ReadConfig(t.Context(), path, false)
	require.NoError(t, err)
	require.Contains(t, cfg.Environments, "staging")
	require.ErrorContains(t, AddEnvironment(path, "staging", &EnvironmentConfig{
		Type: "docker",
	}), inc)
	assert.Equal(t, content, readFile(t, path))
}
