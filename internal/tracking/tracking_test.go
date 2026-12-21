package tracking

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/cliversion"
	"github.com/shopware/shopware-cli/internal/userconfig"
)

// enableTracking isolates user preferences and restores the environment after the test.
func enableTracking(t *testing.T) {
	t.Helper()
	t.Setenv(userconfig.PathEnv, filepath.Join(t.TempDir(), "config.yaml"))
	t.Setenv("DO_NOT_TRACK", "")
	require.NoError(t, os.Unsetenv("DO_NOT_TRACK"))
}

// resetInit resets the lazy initialization so each test starts fresh.
func resetInit(t *testing.T) {
	t.Helper()
	once = sync.Once{}
	id = ""
	addr = ""
}

func TestTrackSendsUDPPayload(t *testing.T) {
	enableTracking(t)
	resetInit(t)
	clearCIEnvVars(t)

	udpAddr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
	assert.NoError(t, err)

	conn, err := net.ListenUDP("udp", udpAddr)
	assert.NoError(t, err)
	defer func() { _ = conn.Close() }()

	// Force initialization, then override addr to point at our test server.
	ensureInitialized()
	addr = conn.LocalAddr().String()

	Track(t.Context(), "test_event", map[string]string{"key": "value"})

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	assert.NoError(t, err)

	var received event
	err = json.Unmarshal(buf[:n], &received)
	assert.NoError(t, err)

	assert.Equal(t, "shopware_cli.test_event", received.Event)
	assert.Equal(t, "value", received.Tags["key"])
	assert.Equal(t, cliversion.Version, received.Tags[TagCLIVersion])
	assert.NotEmpty(t, received.Tags[TagSessionID])
	assert.Equal(t, sessionID, received.Tags[TagSessionID], "every event of a run carries the same session ID")
	assert.NotEmpty(t, received.UserID)
	assert.NotEmpty(t, received.Timestamp)
	assert.NotContains(t, received.Tags, TagRuntime)
}

func TestTrackInAContainerUsesTheHostUserAndNamesTheRuntime(t *testing.T) {
	enableTracking(t)
	resetInit(t)
	clearCIEnvVars(t)
	t.Setenv(UserIDEnv, "host-user")
	t.Setenv(RuntimeEnv, "docker")

	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	ensureInitialized()
	addr = conn.LocalAddr().String()

	Track(t.Context(), "test_event", nil)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	require.NoError(t, err)

	var received event
	require.NoError(t, json.Unmarshal(buf[:n], &received))

	assert.Equal(t, "host-user", received.UserID)
	assert.Equal(t, "docker", received.Tags[TagRuntime])
}

func TestEventsOfAWrapperNameItsRuntime(t *testing.T) {
	enableTracking(t)
	resetInit(t)
	clearCIEnvVars(t)
	t.Setenv(RuntimeEnv, "")
	t.Cleanup(func() { wrapperRuntime.Store(nil) })

	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	ensureInitialized()
	addr = conn.LocalAddr().String()

	WrapCommand("docker")
	Track(t.Context(), "cancelled_before_the_container", nil)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	require.NoError(t, err)

	var received event
	require.NoError(t, json.Unmarshal(buf[:n], &received))
	assert.Equal(t, "docker", received.Tags[TagRuntime])
}

func TestTrackRespectsDoNotTrack(t *testing.T) {
	resetInit(t)
	t.Setenv("DO_NOT_TRACK", "1")

	// Should return without sending anything
	Track(t.Context(), "should_not_send", nil)
}

func TestTrackRespectsUserConfig(t *testing.T) {
	enableTracking(t)
	resetInit(t)
	clearCIEnvVars(t)

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("telemetry: false\n"), 0o600))
	t.Setenv("SHOPWARE_CLI_CONFIG", configPath)

	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	ensureInitialized()
	addr = conn.LocalAddr().String()

	assert.False(t, enabled())
	Track(t.Context(), "should_not_send", nil)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(200*time.Millisecond)))
	_, err = conn.Read(make([]byte, 4096))
	assert.Error(t, err, "no event must be sent when telemetry is disabled in the user config")

	require.NoError(t, os.WriteFile(configPath, []byte("telemetry: true\n"), 0o600))
	assert.True(t, enabled())
	t.Setenv("DO_NOT_TRACK", "1")
	assert.False(t, enabled())
}

// clearCIEnvVars unsets all CI environment variables that resolveID checks,
// so tests run correctly even when executed on CI (e.g. GitHub Actions). It
// also unsets the variables a wrapped CLI gets, so tests run correctly in a
// container of the CLI image.
func clearCIEnvVars(t *testing.T) {
	t.Helper()
	t.Setenv("GITHUB_REPOSITORY", "")
	t.Setenv("CI_PROJECT_URL", "")
	t.Setenv("BITBUCKET_REPO_FULL_NAME", "")
	t.Setenv(UserIDEnv, "")
	t.Setenv(RuntimeEnv, "")
}

func TestResolveIDFromGitHub(t *testing.T) {
	clearCIEnvVars(t)
	t.Setenv("GITHUB_REPOSITORY", "shopware/shopware")

	result := resolveID()

	h := sha256.Sum256([]byte("shopware/shopware"))
	expected := hex.EncodeToString(h[:16])
	assert.Equal(t, expected, result)
}

func TestResolveIDFromGitLab(t *testing.T) {
	clearCIEnvVars(t)
	t.Setenv("CI_PROJECT_URL", "https://gitlab.example.com/group/repo")

	result := resolveID()

	h := sha256.Sum256([]byte("https://gitlab.example.com/group/repo"))
	expected := hex.EncodeToString(h[:16])
	assert.Equal(t, expected, result)
}

func TestResolveIDFromBitbucket(t *testing.T) {
	clearCIEnvVars(t)
	t.Setenv("BITBUCKET_REPO_FULL_NAME", "workspace/repo")

	result := resolveID()

	h := sha256.Sum256([]byte("workspace/repo"))
	expected := hex.EncodeToString(h[:16])
	assert.Equal(t, expected, result)
}

func TestResolveIDPersistsLocally(t *testing.T) {
	clearCIEnvVars(t)
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir) // Linux
	t.Setenv("AppData", tmpDir)         // Windows
	t.Setenv("HOME", tmpDir)            // macOS fallback

	// Ensure config dir exists (OS normally provides this)
	configDir, err := os.UserConfigDir()
	assert.NoError(t, err)
	assert.NoError(t, os.MkdirAll(configDir, 0o755))

	// First call generates and persists
	id1 := resolveID()
	assert.Len(t, id1, 32)

	// Check file was created
	idPath := filepath.Join(configDir, idFileName)
	data, err := os.ReadFile(idPath)
	assert.NoError(t, err)
	assert.Equal(t, id1, string(data))

	// Second call reads from file
	id2 := resolveID()
	assert.Equal(t, id1, id2)
}

func TestResolveIDCIPrioritizedOverLocal(t *testing.T) {
	clearCIEnvVars(t)
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	// Write an existing local ID
	configDir, _ := os.UserConfigDir()
	_ = os.MkdirAll(configDir, 0o755)
	_ = os.WriteFile(filepath.Join(configDir, idFileName), []byte("a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4"), 0o600)

	// Set CI env — should take priority
	t.Setenv("GITHUB_REPOSITORY", "shopware/shopware")

	result := resolveID()

	h := sha256.Sum256([]byte("shopware/shopware"))
	expected := hex.EncodeToString(h[:16])
	assert.Equal(t, expected, result)
}

func TestAWrapperSendsItsOwnCommandEvent(t *testing.T) {
	t.Cleanup(func() { wrapperRuntime.Store(nil) })

	assert.Equal(t, EventCommand, CommandEvent())

	WrapCommand("docker")

	assert.Equal(t, EventCommandWrapper, CommandEvent())
}
