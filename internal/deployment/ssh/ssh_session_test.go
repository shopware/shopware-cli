package ssh

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

type sessionErrorWriter struct{ err error }

func (w sessionErrorWriter) Write([]byte) (int, error) { return 0, w.err }

func TestHostWriterBuffersPrefixesAndFlushes(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	w := &hostWriter{output: &buf, name: "web-1"}

	_, err := io.WriteString(w, "hel")
	require.NoError(t, err)
	assert.Empty(t, buf.String())

	_, err = io.WriteString(w, "lo\nsecond")
	require.NoError(t, err)
	assert.Equal(t, "[web-1] hello\n", buf.String())

	require.NoError(t, w.flush())
	assert.Equal(t, "[web-1] hello\n[web-1] second\n", buf.String())
	require.NoError(t, w.flush())

	// Oversized line without newline flushes at 8192 bytes.
	buf.Reset()
	long := strings.Repeat("a", 8192)
	_, err = io.WriteString(w, long)
	require.NoError(t, err)
	assert.Equal(t, "[web-1] "+long+"\n", buf.String())

	// Propagates downstream write error.
	writeErr := errors.New("broken pipe")
	failing := &hostWriter{output: sessionErrorWriter{err: writeErr}, name: "web-1"}
	_, err = io.WriteString(failing, "line\n")
	require.ErrorIs(t, err, writeErr)
}

func TestReadRolloutLineAndUnchangedAreBounded(t *testing.T) {
	t.Parallel()

	oversized := strings.Repeat("a", 5000) + "\n"
	var stdin bytes.Buffer
	_, err := exchangeSSHDeployment(
		t.Context(),
		&stdin,
		bufio.NewReader(strings.NewReader("UNCHANGED id\n"+oversized)),
		nil,
		sshRolloutInput{Reference: "id"},
		io.Discard,
	)
	require.ErrorIs(t, err, bufio.ErrBufferFull)
}

// scriptedDeployHost simulates the deploy.php line protocol over runtime.Runtime
// without spawning real processes, allowing fast deterministic cohort failure tests.
type scriptedDeployHost struct {
	failAt       string // "start", "stage", "prepare", "activate", "exit"
	unchangedRef string
	closeDelay   time.Duration
	eofObserved  chan struct{}
	eofOnce      sync.Once
	prepared     bool
	activated    bool
	mu           sync.Mutex
}

func (h *scriptedDeployHost) runtime() *runtimetest.Runtime {
	return runtimetest.NewStream(func(ctx context.Context, cmd runtime.Command, opts runtime.Options) (runtime.Process, error) {
		if h.failAt == "start" {
			return nil, errors.New("ssh dial failed")
		}
		var input sshRolloutInput
		if len(cmd.Args) > 0 {
			_ = json.Unmarshal([]byte(cmd.Args[len(cmd.Args)-1]), &input)
		}
		done := make(chan struct{})
		var exitCode int
		var waitErr error
		go func() {
			defer close(done)
			defer func() {
				if h.closeDelay > 0 {
					time.Sleep(h.closeDelay)
				}
			}()
			payload, err := deploymentPayload("deploy")
			if err != nil {
				waitErr = err
				return
			}
			archiveBytes, _ := io.ReadAll(payload.Stdin())
			reader := bufio.NewReader(opts.Stdin)
			if _, err := io.CopyN(io.Discard, reader, int64(len(archiveBytes))); err != nil {
				exitCode = 1
				return
			}
			send := func(line string) {
				_, _ = io.WriteString(opts.Stdout, line+"\n")
			}
			expect := func(want string) bool {
				line, err := reader.ReadString('\n')
				if err != nil {
					h.eofOnce.Do(func() {
						if h.eofObserved != nil {
							close(h.eofObserved)
						}
					})
					return false
				}
				return strings.TrimRight(line, "\r\n") == want
			}

			if h.failAt == "stage" {
				_, _ = io.WriteString(opts.Stderr, "staging failed\n")
				exitCode = 1
				return
			}
			if h.unchangedRef != "" {
				send("UNCHANGED " + input.Reference)
				send(h.unchangedRef)
				send(fmt.Sprintf(`{"reference":%q,"deployment":{"reference":%q},"deployed_at":"2026-12-01T10:00:00Z","active":true,"unchanged":true}`, h.unchangedRef, input.Deployment))
				if input.Coordinated {
					_, _ = reader.ReadString('\n')
					h.eofOnce.Do(func() {
						if h.eofObserved != nil {
							close(h.eofObserved)
						}
					})
				}
				return
			}
			if input.Action == sshDeploymentActivate {
				send("REUSE " + input.Reference)
			} else {
				send("CACHED " + input.Reference)
				send("PREPARE " + input.Reference)
				if !expect("CONTINUE " + input.Reference) {
					exitCode = 1
					return
				}
			}
			if input.Coordinated {
				send("STAGED " + input.Reference)
				if !expect("PREPARE " + input.Reference) {
					exitCode = 1
					return
				}
			}
			h.mu.Lock()
			h.prepared = true
			h.mu.Unlock()
			if h.failAt == "prepare" {
				_, _ = io.WriteString(opts.Stderr, "preparation failed\n")
				exitCode = 1
				return
			}
			send("READY " + input.Reference)
			if !expect("ACTIVATE " + input.Reference) {
				exitCode = 1
				return
			}
			if h.failAt == "activate" {
				_, _ = io.WriteString(opts.Stderr, "activation failed\n")
				exitCode = 1
				return
			}
			h.mu.Lock()
			h.activated = true
			h.mu.Unlock()
			send("ACTIVE " + input.Reference)
			send(fmt.Sprintf(`{"reference":%q,"deployment":{"reference":%q},"deployed_at":"2026-12-01T11:00:00Z","active":true,"unchanged":false}`, input.Reference, input.Deployment))
			if input.Coordinated {
				_, _ = reader.ReadString('\n')
				h.eofOnce.Do(func() {
					if h.eofObserved != nil {
						close(h.eofObserved)
					}
				})
			}
			if h.failAt == "exit" {
				exitCode = 2
			}
		}()
		return runtimetest.NewProcess(func() (runtime.Result, error) {
			<-done
			if ctx.Err() != nil && waitErr == nil {
				return runtime.Result{ExitCode: -1}, ctx.Err()
			}
			return runtime.Result{ExitCode: exitCode}, waitErr
		}), nil
	})
}

func makeScriptedGroup(t *testing.T, scripts map[string]*scriptedDeployHost, migrationHost string) (*sshGroup, string) {
	t.Helper()
	projectRoot := t.TempDir()
	archive := filepath.Join(projectRoot, ".shopware-cli", "deployments", "release-one.tar.gz")
	testhelper.WriteFile(t, archive, "fake-tar-gz")

	var hosts []sshHost
	for name, script := range scripts {
		store := &memoryInitializationStore{}
		store.states[0].Initialized = true
		backend := &SSH{
			name:      name,
			root:      projectRoot,
			directory: "/srv/" + name + "/current",
			initStore: store,
			runner:    script.runtime(),
			env:       &shop.EnvironmentConfig{Type: executor.TypeSSH, SSH: &shop.EnvironmentSSHConfig{Host: name + ".invalid", Directory: "/srv/" + name + "/current"}},
		}
		hosts = append(hosts, sshHost{name: name, backend: backend})
	}
	group, err := newSSHGroup(hosts, migrationHost, 2)
	require.NoError(t, err)
	return group, "release-one"
}

func TestSSHGroupCoordinateFailureModes(t *testing.T) {
	t.Parallel()

	t.Run("staging failure aborts before preparation and releases healthy locks concurrently", func(t *testing.T) {
		t.Parallel()
		healthyEOF := make(chan struct{})
		slow := &scriptedDeployHost{failAt: "stage", closeDelay: 80 * time.Millisecond}
		healthy := &scriptedDeployHost{eofObserved: healthyEOF}
		group, ref := makeScriptedGroup(t, map[string]*scriptedDeployHost{
			"a-slow":    slow,
			"b-healthy": healthy,
		}, "b-healthy")

		var out bytes.Buffer
		_, err := group.RolloutDeployment(t.Context(), deployment.Deployment{Reference: ref}, &out)
		require.ErrorContains(t, err, "a-slow=failed staging; not activated")
		require.ErrorContains(t, err, "b-healthy=not activated")
		assert.False(t, healthy.prepared, "healthy host must not prepare after peer staging failure")
		assert.False(t, healthy.activated)
		select {
		case <-healthyEOF:
		default:
			t.Fatal("healthy host did not receive EOF to release its deployment lock")
		}
	})

	t.Run("migration host preparation failure skips follower preparation and activation", func(t *testing.T) {
		t.Parallel()
		follower := &scriptedDeployHost{}
		migration := &scriptedDeployHost{failAt: "prepare"}
		group, ref := makeScriptedGroup(t, map[string]*scriptedDeployHost{
			"web-a": follower,
			"web-b": migration,
		}, "web-b")

		var out bytes.Buffer
		_, err := group.RolloutDeployment(t.Context(), deployment.Deployment{Reference: ref}, &out)
		require.ErrorContains(t, err, "migration host web-b")
		require.ErrorContains(t, err, "web-b=failed preparation; not activated")
		assert.False(t, follower.prepared, "follower must not prepare when migration host fails")
		assert.False(t, follower.activated)
		assert.Contains(t, out.String(), "[web-b] preparation failed")
	})

	t.Run("follower preparation failure aborts activation across all hosts", func(t *testing.T) {
		t.Parallel()
		follower := &scriptedDeployHost{failAt: "prepare"}
		migration := &scriptedDeployHost{}
		group, ref := makeScriptedGroup(t, map[string]*scriptedDeployHost{
			"web-a": follower,
			"web-b": migration,
		}, "web-b")

		_, err := group.RolloutDeployment(t.Context(), deployment.Deployment{Reference: ref}, io.Discard)
		require.ErrorContains(t, err, "web-a=failed preparation; not activated")
		assert.True(t, migration.prepared)
		assert.False(t, migration.activated)
		assert.False(t, follower.activated)
	})

	t.Run("partial activation reports exact per-host state", func(t *testing.T) {
		t.Parallel()
		first := &scriptedDeployHost{}
		second := &scriptedDeployHost{failAt: "activate"}
		group, ref := makeScriptedGroup(t, map[string]*scriptedDeployHost{
			"web-a": first,
			"web-b": second,
		}, "web-b")

		_, err := group.RolloutDeployment(t.Context(), deployment.Deployment{Reference: ref}, io.Discard)
		require.ErrorContains(t, err, "web-a=activated, web-b=failed activation; state unknown")
		require.ErrorContains(t, err, "no automatic rollback")
		assert.True(t, first.activated)
		assert.False(t, second.activated)
	})

	t.Run("unchanged cohort returns unchanged migration result without activating", func(t *testing.T) {
		t.Parallel()
		first := &scriptedDeployHost{unchangedRef: "prev-ref"}
		second := &scriptedDeployHost{unchangedRef: "prev-ref"}
		group, ref := makeScriptedGroup(t, map[string]*scriptedDeployHost{
			"web-a": first,
			"web-b": second,
		}, "web-b")

		result, err := group.RolloutDeployment(t.Context(), deployment.Deployment{Reference: ref}, io.Discard)
		require.NoError(t, err)
		assert.True(t, result.Active)
		assert.True(t, result.Unchanged)
		assert.Equal(t, "prev-ref", result.Reference)
		assert.NotNil(t, result.DeployedAt)
	})

	t.Run("start failure reports state unknown without leaking sessions", func(t *testing.T) {
		t.Parallel()
		broken := &scriptedDeployHost{failAt: "start"}
		healthy := &scriptedDeployHost{}
		group, ref := makeScriptedGroup(t, map[string]*scriptedDeployHost{
			"web-a": broken,
			"web-b": healthy,
		}, "web-b")

		_, err := group.RolloutDeployment(t.Context(), deployment.Deployment{Reference: ref}, io.Discard)
		require.ErrorContains(t, err, "web-a=failed staging; state unknown")
		assert.False(t, healthy.activated)
	})
}
