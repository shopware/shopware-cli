package ssh

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
	"github.com/shopware/shopware-cli/internal/shop"
)

func TestRemotePHPRuntimeDelegatesToHostRuntime(t *testing.T) {
	t.Parallel()

	target, err := executor.New("/project", &shop.EnvironmentConfig{
		Type: executor.TypeSSH,
		SSH: &shop.EnvironmentSSHConfig{
			Host:       "shop.example.com",
			User:       "deploy",
			Port:       2222,
			Directory:  "/srv/shop/current",
			BecomeUser: "shop",
			PHPBinary:  "/usr/bin/php8.4",
		},
	}, &shop.Config{})
	require.NoError(t, err)

	fakeHost := runtimetest.New(func(runtime.Command) runtimetest.Reply {
		return runtimetest.Reply{Stdout: "ok"}
	})
	rt := remotePHPRuntime{host: fakeHost, transport: target.(*executor.SSHExecutor)}

	var stdout bytes.Buffer
	proc, err := rt.Start(t.Context(), runtime.Command{Name: "php", Args: []string{"-v"}}, runtime.Options{Stdout: &stdout})
	require.NoError(t, err)
	res, err := proc.Wait()
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.Equal(t, "ok", stdout.String())

	started := fakeHost.Only(t, "ssh")
	assert.Contains(t, started.Args, "deploy@shop.example.com")
	assert.Contains(t, started.Args, "-p")
	assert.Contains(t, started.Args, "2222")
	assert.Equal(t, "exec sudo -n -H -u shop -- /usr/bin/php8.4 -v", started.Args[len(started.Args)-1])
}

func TestDeploymentPayloadMemoization(t *testing.T) {
	t.Parallel()

	first, err := deploymentPayload("list")
	require.NoError(t, err)
	second, err := deploymentPayload("list")
	require.NoError(t, err)
	assert.Same(t, first, second)

	a, err := io.ReadAll(first.Stdin())
	require.NoError(t, err)
	b, err := io.ReadAll(second.Stdin())
	require.NoError(t, err)
	assert.Equal(t, a, b)
}

func TestSSHNilRunnerFailsCleanly(t *testing.T) {
	t.Parallel()

	s := &SSH{directory: "/srv/shop/current"}
	_, err := s.ListRollouts(t.Context())
	require.ErrorContains(t, err, "SSH runtime is not configured")

	_, err = s.openDeploymentSession(t.Context(), sshRolloutInput{Root: "/srv/shop", Reference: "id"}, io.Discard, false)
	require.ErrorContains(t, err, "SSH runtime is not configured")
}

func TestSSHGroupListRolloutsPartialFailureAndSorting(t *testing.T) {
	t.Parallel()

	t1 := "2026-12-01T10:00:00Z"
	t2 := "2026-12-01T12:00:00Z"
	hostA := &SSH{
		name: "web-a", directory: "/srv/a/current",
		runner: runtimetest.New(func(runtime.Command) runtimetest.Reply {
			return runtimetest.Reply{Stdout: fmt.Sprintf(`[
				{"reference":"ref-old","deployment":{"reference":"/tmp/old.tar.gz"},"active":false,"deployed_at":%q},
				{"reference":"ref-same","deployment":{"reference":"same"},"active":true,"deployed_at":%q}
			]`, t1, t2)}
		}),
	}
	hostB := &SSH{
		name: "web-b", directory: "/srv/b/current",
		runner: runtimetest.New(func(runtime.Command) runtimetest.Reply {
			return runtimetest.Reply{Stdout: fmt.Sprintf(`[
				{"reference":"ref-nil","deployment":{"reference":"legacy"},"active":false,"deployed_at":null},
				{"reference":"ref-same","deployment":{"reference":"same"},"active":true,"deployed_at":%q}
			]`, t2)}
		}),
	}
	hostC := &SSH{
		name: "web-c", directory: "/srv/c/current",
		runner: runtimetest.New(func(runtime.Command) runtimetest.Reply {
			return runtimetest.Reply{Stderr: "connection refused", ExitCode: 255}
		}),
	}

	group, err := newSSHGroup([]sshHost{{"web-a", hostA}, {"web-b", hostB}, {"web-c", hostC}}, "web-a", 3)
	require.NoError(t, err)

	rollouts, err := group.ListRollouts(t.Context())
	require.ErrorContains(t, err, "host web-c: unavailable; deployment state unknown")
	require.Len(t, rollouts, 4)
	assert.Equal(t, "web-a", rollouts[0].Host)
	assert.Equal(t, "ref-same", rollouts[0].Reference)
	assert.Equal(t, "web-b", rollouts[1].Host)
	assert.Equal(t, "ref-same", rollouts[1].Reference)
	assert.Equal(t, "web-a", rollouts[2].Host)
	assert.Equal(t, "old", rollouts[2].Deployment.Name)
	assert.Equal(t, "web-b", rollouts[3].Host)
	assert.Nil(t, rollouts[3].DeployedAt)
}

func TestSSHGroupActivateDeploymentValidationAndMismatch(t *testing.T) {
	t.Parallel()

	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)
	hostA := &SSH{
		name: "web-a", directory: "/srv/a/current",
		runner: runtimetest.New(func(runtime.Command) runtimetest.Reply {
			return runtimetest.Reply{Stdout: fmt.Sprintf(`[{"deployment":{"reference":"rel-1","name":"rel-1"},"active":true,"sha256":%q}]`, hashA)}
		}),
	}
	hostB := &SSH{
		name: "web-b", directory: "/srv/b/current",
		runner: runtimetest.New(func(runtime.Command) runtimetest.Reply {
			return runtimetest.Reply{Stdout: fmt.Sprintf(`[{"deployment":{"reference":"rel-1","name":"rel-1"},"active":true,"sha256":%q}]`, hashB)}
		}),
	}
	group, err := newSSHGroup([]sshHost{{"web-a", hostA}, {"web-b", hostB}}, "web-a", 2)
	require.NoError(t, err)

	_, err = group.ActivateDeployment(t.Context(), deployment.Deployment{Reference: "../bad"}, io.Discard)
	require.ErrorContains(t, err, "invalid retained deployment name")

	candidates, err := group.RollbackCandidates(t.Context())
	require.NoError(t, err)
	assert.Empty(t, candidates, "mismatched checksums across hosts must not be offered as rollback candidates")

	_, err = group.ActivateDeployment(t.Context(), deployment.Deployment{Reference: "rel-1"}, io.Discard)
	require.ErrorContains(t, err, "not retained with the same checksum on every SSH host")
}
