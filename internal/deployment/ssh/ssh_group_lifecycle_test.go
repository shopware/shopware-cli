package ssh

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

// newLocalPHPBackend creates a real SSH backend executing packaged PHP locally
// via orchestration/runtime/local, exercising the entire Go client + PHP payload
// integration without fake SSH shell scripts.
func newLocalPHPBackend(t *testing.T, name, projectRoot, remoteRoot string) *SSH {
	t.Helper()
	testhelper.RequireTool(t, "php")
	t.Cleanup(func() {
		// Sealed releases are read-only; restore owner write before TempDir cleanup.
		_ = exec.CommandContext(context.WithoutCancel(t.Context()), "chmod", "-R", "u+rwX", remoteRoot).Run()
	})
	sharedFiles := []string{".env.local"}
	sharedDirs := []string{"files"}
	env := &shop.EnvironmentConfig{
		Type: executor.TypeSSH,
		SSH: &shop.EnvironmentSSHConfig{
			Host:      name + ".local",
			Directory: filepath.Join(remoteRoot, "current"),
			Shared:    &shop.EnvironmentSSHSharedConfig{Files: &sharedFiles, Directories: &sharedDirs},
		},
	}
	s := &SSH{
		name:      name,
		runner:    local.New(),
		directory: env.SSH.Directory,
		root:      projectRoot,
		config:    &shop.Config{},
		env:       env,
	}
	s.initStore = sshInitializationStore{ssh: s}
	return s
}

func TestSSHEndToEndLifecycleThroughRuntime(t *testing.T) {
	projectRoot := t.TempDir()
	remoteRoot := t.TempDir()
	backend := newLocalPHPBackend(t, "web", projectRoot, remoteRoot)

	// 1. Inspect uninitialized, then initialize via real sshInitializationStore.
	state, err := backend.initStore.Inspect(t.Context())
	require.NoError(t, err)
	assert.False(t, state.Initialized)

	require.NoError(t, backend.InitializeDeployment(t.Context(), deployment.InitializationOptions{
		Config: &deployment.InitializationConfig{
			RuntimeValues: map[string]string{
				"APP_URL":      "https://shop.example.com",
				"DATABASE_URL": "mysql://shop:secret@127.0.0.1:3306/shopware",
			},
		},
	}))
	state, err = backend.initStore.Inspect(t.Context())
	require.NoError(t, err)
	assert.True(t, state.Initialized)
	assert.Contains(t, state.RuntimeKeys, "APP_SECRET")

	// 2. Roll out two named archives through SSH.RolloutDeployment.
	archiveBytes := deploymentTestArchive(t, map[string]string{
		"vendor/bin/shopware-deployment-helper": "<?php echo 'helper ran', PHP_EOL;",
		"public/index.php":                      "<?php",
	})
	deploymentsDir := filepath.Join(projectRoot, ".shopware-cli", "deployments")
	require.NoError(t, os.MkdirAll(deploymentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(deploymentsDir, "release-one.tar.gz"), archiveBytes, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(deploymentsDir, "release-two.tar.gz"), archiveBytes, 0o644))

	var output bytes.Buffer
	first, err := backend.RolloutDeployment(t.Context(), deployment.Deployment{Reference: "release-one"}, &output)
	require.NoError(t, err, output.String())
	assert.True(t, first.Active)
	assert.False(t, first.Unchanged)
	assert.NotNil(t, first.DeployedAt)
	assert.Equal(t, "release-one", first.Deployment.Reference)

	second, err := backend.RolloutDeployment(t.Context(), deployment.Deployment{Reference: "release-two"}, &output)
	require.NoError(t, err, output.String())
	assert.True(t, second.Active)
	assert.False(t, second.Unchanged)
	assert.NotNil(t, second.DeployedAt)

	// 3. List rollouts, rollback candidates, and log references through Go wrappers.
	rollouts, err := backend.ListRollouts(t.Context())
	require.NoError(t, err)
	require.Len(t, rollouts, 2)
	assert.Equal(t, second.Reference, rollouts[0].Reference)
	assert.True(t, rollouts[0].Active)
	assert.False(t, rollouts[1].Active)

	candidates, err := backend.RollbackCandidates(t.Context())
	require.NoError(t, err)
	require.Len(t, candidates, 2)
	assert.Equal(t, "release-two", candidates[0].Deployment.Reference)
	assert.True(t, candidates[0].Active)

	logRefs, err := backend.DeploymentLogReferences(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"release-one", "release-two"}, logRefs)

	var logBuf bytes.Buffer
	require.NoError(t, backend.WriteDeploymentLogs(t.Context(), deployment.Deployment{Reference: "release-one"}, &logBuf))
	assert.Equal(t, "helper ran\n", logBuf.String())

	// 4. Roll back to release-one and verify unchanged repeat.
	rollback, err := backend.ActivateDeployment(t.Context(), deployment.Deployment{Reference: "release-one"}, &output)
	require.NoError(t, err, output.String())
	assert.True(t, rollback.Active)
	assert.False(t, rollback.Unchanged)
	assert.NotNil(t, rollback.DeployedAt)

	repeated, err := backend.ActivateDeployment(t.Context(), deployment.Deployment{Reference: "release-one"}, &output)
	require.NoError(t, err, output.String())
	assert.True(t, repeated.Active)
	assert.True(t, repeated.Unchanged)
	assert.Equal(t, rollback.Reference, repeated.Reference)

	// 5. Prune release-two after aging its deactivation timestamp.
	ageDeactivation(t, remoteRoot, "release-two", second.Reference)
	pruned, err := backend.PruneDeployments(t.Context(), deployment.DeploymentPruneOptions{Keep: 1})
	require.NoError(t, err)
	assert.Equal(t, []deployment.Deployment{{Reference: "release-two"}}, pruned.Deployments)
	assert.NoDirExists(t, filepath.Join(remoteRoot, "releases", "release-two"))
	assert.Equal(t, executor.TypeSSH, backend.Type())
}

func TestSSHGroupEndToEndLifecycleThroughRuntime(t *testing.T) {
	projectRoot := t.TempDir()
	rootA := t.TempDir()
	rootB := t.TempDir()
	hostA := newLocalPHPBackend(t, "web-a", projectRoot, rootA)
	hostB := newLocalPHPBackend(t, "web-b", projectRoot, rootB)

	// Pre-provision shared directories on both hosts and initialize both.
	for _, dir := range []string{rootA, rootB} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "shared", "files"), 0o755))
	}
	initCfg := deployment.InitializationOptions{
		Config: &deployment.InitializationConfig{
			RuntimeValues: map[string]string{
				"APP_URL":      "https://shop.example.com",
				"DATABASE_URL": "mysql://shop:secret@127.0.0.1:3306/shopware",
				"APP_SECRET":   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			},
		},
	}
	require.NoError(t, hostA.InitializeDeployment(t.Context(), initCfg))
	require.NoError(t, hostB.InitializeDeployment(t.Context(), initCfg))

	group, err := newSSHGroup([]sshHost{
		{name: "web-a", backend: hostA},
		{name: "web-b", backend: hostB},
	}, "web-b", 2)
	require.NoError(t, err)
	assert.Equal(t, executor.TypeSSH, group.Type())

	archiveBytes := deploymentTestArchive(t, map[string]string{
		"vendor/bin/shopware-deployment-helper": "<?php echo 'migration-helper-ran', PHP_EOL;",
		"bin/console":                           "<?php echo 'follower-warmup-ran', PHP_EOL;",
		"public/index.php":                      "<?php",
	})
	deploymentsDir := filepath.Join(projectRoot, ".shopware-cli", "deployments")
	require.NoError(t, os.MkdirAll(deploymentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(deploymentsDir, "cohort-one.tar.gz"), archiveBytes, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(deploymentsDir, "cohort-two.tar.gz"), archiveBytes, 0o644))

	// RolloutCandidates delegates to migration host's local project directory.
	localCandidates, err := group.RolloutCandidates(t.Context())
	require.NoError(t, err)
	require.Len(t, localCandidates, 2)

	// 1. Coordinated rollout of cohort-one.
	var output bytes.Buffer
	first, err := group.RolloutDeployment(t.Context(), deployment.Deployment{Reference: "cohort-one"}, &output)
	require.NoError(t, err, output.String())
	assert.True(t, first.Active)
	assert.False(t, first.Unchanged)
	assert.NotNil(t, first.DeployedAt)
	assert.Contains(t, output.String(), "[web-b] migration-helper-ran")
	assert.Contains(t, output.String(), "[web-a] follower-warmup-ran")

	for _, dir := range []string{rootA, rootB} {
		target, err := os.Readlink(filepath.Join(dir, "current"))
		require.NoError(t, err)
		assert.Equal(t, "releases/cohort-one", target)
	}

	// 2. Coordinated rollout of cohort-two.
	second, err := group.RolloutDeployment(t.Context(), deployment.Deployment{Reference: "cohort-two"}, &output)
	require.NoError(t, err, output.String())
	assert.True(t, second.Active)
	assert.False(t, second.Unchanged)

	// 3. ListRollouts merges both hosts and tags each row with Host.
	rollouts, err := group.ListRollouts(t.Context())
	require.NoError(t, err)
	require.Len(t, rollouts, 4)
	assert.ElementsMatch(t, []string{"web-a", "web-b"}, []string{rollouts[0].Host, rollouts[1].Host})
	assert.True(t, rollouts[0].Active)
	assert.True(t, rollouts[1].Active)

	// 4. RollbackCandidates intersects across hosts with matching SHA256.
	rollbackCandidates, err := group.RollbackCandidates(t.Context())
	require.NoError(t, err)
	require.Len(t, rollbackCandidates, 2)
	assert.Equal(t, "cohort-two", rollbackCandidates[0].Deployment.Reference)
	assert.True(t, rollbackCandidates[0].Active)

	// 5. Coordinated rollback to cohort-one, then unchanged repeat.
	rolledBack, err := group.ActivateDeployment(t.Context(), deployment.Deployment{Reference: "cohort-one"}, &output)
	require.NoError(t, err, output.String())
	assert.True(t, rolledBack.Active)
	assert.False(t, rolledBack.Unchanged)
	for _, dir := range []string{rootA, rootB} {
		target, err := os.Readlink(filepath.Join(dir, "current"))
		require.NoError(t, err)
		assert.Equal(t, "releases/cohort-one", target)
	}

	unchanged, err := group.ActivateDeployment(t.Context(), deployment.Deployment{Reference: "cohort-one"}, &output)
	require.NoError(t, err, output.String())
	assert.True(t, unchanged.Active)
	assert.True(t, unchanged.Unchanged)

	// 6. Logs delegate to the migration host.
	refs, err := group.DeploymentLogReferences(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"cohort-one", "cohort-two"}, refs)
	var logs bytes.Buffer
	require.NoError(t, group.WriteDeploymentLogs(t.Context(), deployment.Deployment{Reference: "cohort-one"}, &logs))
	assert.Equal(t, "migration-helper-ran\n", logs.String())
}
