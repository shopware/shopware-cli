package tracking

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shopware/shopware-cli/internal/cliversion"
	"github.com/shopware/shopware-cli/internal/userconfig"
	"github.com/shopware/shopware-cli/logging"
)

const (
	defaultTrackingDomain = "udp.usage.shopware.io"
	defaultTrackingPort   = "9000"
	eventPrefix           = "shopware_cli."
	idFileName            = ".shopware-cli-id"
)

// A command can run in a container by starting the CLI again in its image.
// The host CLI is then a wrapper and the CLI in the container is the wrapped
// CLI. The wrapper reports only EventCommandWrapper. The wrapped CLI reports
// like any other CLI, as the same user. The wrapper sets these variables for
// it.
const (
	// UserIDEnv gives a wrapped CLI the user ID of its wrapper.
	UserIDEnv = "SHOPWARE_CLI_TRACKING_USER_ID"
	// RuntimeEnv gives a wrapped CLI the name of the runtime it runs in,
	// such as "docker".
	RuntimeEnv = "SHOPWARE_CLI_TRACKING_RUNTIME"
)

var wrapperRuntime atomic.Pointer[string]

// WrapCommand marks this process as a wrapper that runs its command in the
// runtime, such as "docker". All later events carry the runtime.
func WrapCommand(runtime string) {
	wrapperRuntime.Store(&runtime)
}

// CommandEvent returns the event this process sends for its command.
func CommandEvent() string {
	if wrapperRuntime.Load() != nil {
		return EventCommandWrapper
	}

	return EventCommand
}

// UserID returns the user ID of this CLI, or "" when telemetry is disabled.
func UserID() string {
	if !enabled() {
		return ""
	}

	ensureInitialized()

	return id
}

type event struct {
	Event     string            `json:"event"`
	Tags      map[string]string `json:"tags"`
	UserID    string            `json:"user_id"`
	Timestamp string            `json:"timestamp"`
}

var (
	id   string
	addr string
	once sync.Once
	// sessionID links the events of one CLI run. It is random and only kept in memory.
	sessionID = rand.Text()
)

func ensureInitialized() {
	once.Do(func() {
		domain := os.Getenv("SHOPWARE_TRACKING_DOMAIN")
		if domain == "" {
			domain = defaultTrackingDomain
		}
		addr = net.JoinHostPort(domain, defaultTrackingPort)

		id = resolveID()
	})
}

// resolveID returns a stable user ID. A wrapped CLI uses the ID that its
// wrapper passes in UserIDEnv. On CI systems it derives a deterministic
// ID from environment variables so the same repository always maps to the same
// tracking identity. On local machines it persists a random ID to the user
// config directory.
func resolveID() string {
	if given := os.Getenv(UserIDEnv); given != "" {
		return given
	}

	// CI systems: derive a deterministic ID from repository identifiers.
	// Use values that are globally unique across instances:
	// - GITHUB_REPOSITORY: "owner/repo" (unique within github.com)
	// - CI_PROJECT_URL: "https://gitlab.example.com/group/repo" (includes hostname, unique across GitLab instances)
	// - BITBUCKET_REPO_FULL_NAME: "workspace/repo" (unique within bitbucket.org)
	ciEnvVars := []string{
		"GITHUB_REPOSITORY",
		"CI_PROJECT_URL",
		"BITBUCKET_REPO_FULL_NAME",
	}
	for _, envVar := range ciEnvVars {
		if v := os.Getenv(envVar); v != "" {
			h := sha256.Sum256([]byte(v))
			return hex.EncodeToString(h[:16])
		}
	}

	// Local: try to load a persisted ID from the config directory.
	if configDir, err := os.UserConfigDir(); err == nil {
		idPath := filepath.Join(configDir, idFileName)

		if data, err := os.ReadFile(idPath); err == nil && len(data) == 32 {
			return string(data)
		}

		// Generate and persist a new random ID.
		b := make([]byte, 16)
		if _, err := rand.Read(b); err == nil {
			newID := hex.EncodeToString(b)
			_ = os.WriteFile(idPath, []byte(newID), 0o600)
			return newID
		}
	}

	// Fallback: generate an ephemeral random ID.
	b := make([]byte, 16)
	if _, err := rand.Read(b); err == nil {
		return hex.EncodeToString(b)
	}
	return ""
}

// enabled reports whether telemetry is allowed. DO_NOT_TRACK disables it, as
// does "telemetry: false" in the user config file.
func enabled() bool {
	if _, ok := os.LookupEnv("DO_NOT_TRACK"); ok {
		return false
	}

	cfg, _ := userconfig.Load()
	return cfg.TelemetryEnabled()
}

func Track(ctx context.Context, eventName string, tags map[string]string) {
	if !enabled() {
		return
	}

	ensureInitialized()

	// Every event carries the CLI version, so dev builds can be excluded anywhere,
	// and the session ID, so the events of one run can be linked.
	tags = maps.Clone(tags)
	if tags == nil {
		tags = make(map[string]string)
	}
	tags[TagCLIVersion] = cliversion.Version
	tags[TagSessionID] = sessionID

	// Only a wrapper and its wrapped CLI have this tag.
	if name := os.Getenv(RuntimeEnv); name != "" {
		tags[TagRuntime] = name
	} else if wrapper := wrapperRuntime.Load(); wrapper != nil {
		tags[TagRuntime] = *wrapper
	}

	e := event{
		Event:     eventPrefix + eventName,
		Tags:      tags,
		UserID:    id,
		Timestamp: time.Now().Format(time.RFC3339),
	}

	payload, err := json.Marshal(e)
	if err != nil {
		logging.FromContext(ctx).Debugf("Tracking: failed to marshal event: %v", err)
		return
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", addr)
	if err != nil {
		logging.FromContext(ctx).Debugf("Tracking: failed to connect: %v", err)
		return
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.Write(payload); err != nil {
		logging.FromContext(ctx).Debugf("Tracking: failed to send event: %v", err)
	}
}
