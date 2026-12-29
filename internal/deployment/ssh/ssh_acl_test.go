package ssh

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

// TestSSHRolloutWithHTTPUserMockedACL verifies the http_user ACL workflow on
// every Unix platform (including macOS and single-UID Linux CI namespaces) by
// recording setfacl calls with a stub id/setfacl pair on PATH.
func TestSSHRolloutWithHTTPUserMockedACL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stub tools require a POSIX shell")
	}
	testhelper.RequireTool(t, "php")

	bin := t.TempDir()
	aclLog := filepath.Join(bin, "setfacl.log")
	testhelper.WriteFile(t, filepath.Join(bin, "id"), testhelper.ShellScript(t, `
if [ "$1" = "-u" ] && [ "$2" = "--" ] && [ "$3" = "www-data" ]; then
    echo 33
    exit 0
fi
if [ "$1" = "-u" ]; then
    echo 1000
    exit 0
fi
exit 1
`))
	require.NoError(t, os.Chmod(filepath.Join(bin, "id"), 0o755))
	testhelper.WriteFile(t, filepath.Join(bin, "setfacl"), testhelper.ShellScript(t, `
if [ -n "$FAIL_SETFACL" ]; then
    echo "setfacl denied" >&2
    exit 1
fi
printf '%s\n' "$*" >> "$SETFACL_LOG"
`))
	require.NoError(t, os.Chmod(filepath.Join(bin, "setfacl"), 0o755))
	t.Setenv("SETFACL_LOG", aclLog)
	t.Setenv("FAIL_SETFACL", "")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	projectRoot := t.TempDir()
	remoteRoot := t.TempDir()
	t.Cleanup(func() {
		_ = exec.CommandContext(context.WithoutCancel(t.Context()), "chmod", "-R", "u+rwX", remoteRoot).Run()
	})
	testhelper.WriteFile(t, filepath.Join(remoteRoot, "shared/.env.local"), "APP_ENV=prod\n")
	require.NoError(t, os.Chmod(filepath.Join(remoteRoot, "shared/.env.local"), 0o600))
	testhelper.WriteFile(t, filepath.Join(remoteRoot, ".shopware-cli/initialized"), "INITIALIZED=\"1\"\n")

	archiveBytes := deploymentTestArchive(t, map[string]string{
		"vendor/bin/shopware-deployment-helper": `<?php mkdir('var/cache/prod_test'); file_put_contents('var/cache/generated', 'cached');`,
		"vendor/ezyang/htmlpurifier/README":     "HTMLPurifier",
		"public/media/nested/seed":              "media",
	})
	deploymentsDir := filepath.Join(projectRoot, ".shopware-cli", "deployments")
	require.NoError(t, os.MkdirAll(deploymentsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(deploymentsDir, "acl-one.tar.gz"), archiveBytes, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(deploymentsDir, "acl-fail.tar.gz"), archiveBytes, 0o644))

	sharedFiles := []string{".env.local"}
	sharedDirs := []string{"public/media"}
	env := &shop.EnvironmentConfig{
		Type: executor.TypeSSH,
		SSH: &shop.EnvironmentSSHConfig{
			Host:      "acl.local",
			Directory: filepath.Join(remoteRoot, "current"),
			HTTPUser:  "www-data",
			Shared:    &shop.EnvironmentSSHSharedConfig{Files: &sharedFiles, Directories: &sharedDirs},
		},
	}
	backend := &SSH{
		name: "acl", runner: local.New(), directory: env.SSH.Directory,
		root: projectRoot, config: &shop.Config{}, env: env,
	}
	backend.initStore = sshInitializationStore{ssh: backend}

	// Failing setfacl leaves the shared directory unpublished.
	t.Setenv("FAIL_SETFACL", "1")
	_, err := backend.RolloutDeployment(t.Context(), deployment.Deployment{Reference: "acl-fail"}, nil)
	require.Error(t, err)
	assert.NoDirExists(t, filepath.Join(remoteRoot, "shared/public/media"))

	// Succeeding rollout applies ACLs to shared file, shared dir, runtime cache, and HTMLPurifier dirs.
	t.Setenv("FAIL_SETFACL", "")
	var out bytes.Buffer
	res, err := backend.RolloutDeployment(t.Context(), deployment.Deployment{Reference: "acl-one"}, &out)
	require.NoError(t, err, out.String())
	assert.True(t, res.Active)

	recorded, err := os.ReadFile(aclLog)
	require.NoError(t, err)
	logText := string(recorded)
	assert.Contains(t, logText, "u:33:r -- "+filepath.Join(remoteRoot, "shared/.env.local"))
	// ACLs are applied on the extracted seed directory before renaming into shared/.
	assert.Contains(t, logText, "u:33:rwx,u:1000:rwx,d:u:33:rwx,d:u:1000:rwx -- "+filepath.Join(remoteRoot, "releases/acl-one/public/media"))
	assert.Contains(t, logText, "u:33:rwx,u:1000:rwx,d:u:33:rwx,d:u:1000:rwx -- "+filepath.Join(remoteRoot, "runtime/acl-one/cache"))
	for _, serializer := range []string{"HTML", "CSS", "URI"} {
		assert.DirExists(t, filepath.Join(remoteRoot, "runtime/acl-one/cache/prod_test", serializer))
	}

	// Switching away from http_user refuses reusing the ACL-prepared release.
	backend.env.SSH.HTTPUser = ""
	var mismatchOut bytes.Buffer
	_, err = backend.RolloutDeployment(t.Context(), deployment.Deployment{Reference: "acl-one"}, &mismatchOut)
	require.Error(t, err)
	assert.Contains(t, mismatchOut.String(), "different PHP runtime user")
	candidates, err := backend.RollbackCandidates(t.Context())
	require.NoError(t, err)
	assert.Empty(t, candidates)
}
