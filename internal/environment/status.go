package environment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"gopkg.in/yaml.v3"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
)

// Status is the remembered outcome of the last test of an environment.
type Status struct {
	Ready    bool      `json:"ready"`
	Limited  bool      `json:"limited,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	TestedAt time.Time `json:"tested_at"`
	// Fingerprint identifies the configuration that was tested, so an edited
	// environment counts as untested again.
	Fingerprint string `json:"fingerprint"`
}

// Store keeps test results per project config file in the user's cache
// directory. Results describe what this machine can reach, so they do not
// belong in the committed project config.
type Store struct {
	path     string
	statuses map[string]Status
}

// OpenStore loads the results remembered for the project config at configPath.
// A missing or unreadable cache file yields an empty store.
func OpenStore(configPath string) *Store {
	if abs, err := filepath.Abs(configPath); err == nil {
		configPath = abs
	}
	sum := sha256.Sum256([]byte(configPath))

	path := filepath.Join(system.GetShopwareCliCacheDir(), "environments", hex.EncodeToString(sum[:8])+".json")
	statuses, _ := readStatuses(path)
	return &Store{
		path:     path,
		statuses: statuses,
	}
}

func readStatuses(path string) (map[string]Status, error) {
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var statuses map[string]Status
	if json.Unmarshal(content, &statuses) != nil || statuses == nil {
		statuses = make(map[string]Status)
	}
	return statuses, nil
}

// Lookup returns the last result for an environment. Tested is false when the
// environment was never tested or changed since.
func (s *Store) Lookup(name string, env *shop.EnvironmentConfig) (status Status, tested bool, changed bool) {
	status, ok := s.statuses[name]
	if !ok {
		return Status{}, false, false
	}
	if status.Fingerprint != fingerprint(env) {
		return Status{}, false, true
	}
	return status, true, false
}

// Record remembers the result of testing env.
func (s *Store) Record(env *shop.EnvironmentConfig, result Result) error {
	return s.update(func(statuses map[string]Status) {
		statuses[result.Name] = Status{
			Ready:       result.Ready,
			Limited:     result.Limited,
			Reason:      result.Reason,
			TestedAt:    result.TestedAt,
			Fingerprint: fingerprint(env),
		}
	})
}

// Rename moves a remembered result to the new environment name.
func (s *Store) Rename(from, to string) error {
	return s.update(func(statuses map[string]Status) {
		if status, ok := statuses[from]; ok {
			delete(statuses, from)
			statuses[to] = status
		}
	})
}

// Forget drops the remembered result of a removed environment.
func (s *Store) Forget(name string) error {
	return s.update(func(statuses map[string]Status) { delete(statuses, name) })
}

// Lock a separate file so replacing the cache never changes the lock inode.
// Reload inside the lock because other CLI processes can finish tests while
// this process is still probing hosts.
func (s *Store) update(change func(map[string]Status)) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("cannot create environment cache directory: %w", err)
	}
	lock := flock.New(s.path + ".lock")
	if err := lock.Lock(); err != nil {
		return fmt.Errorf("cannot lock environment cache: %w", err)
	}
	defer func() { _ = lock.Unlock() }()
	statuses, err := readStatuses(s.path)
	if err != nil {
		return fmt.Errorf("cannot read environment cache: %w", err)
	}
	change(statuses)
	if err := writeStatuses(s.path, statuses); err != nil {
		return fmt.Errorf("cannot store environment status: %w", err)
	}
	s.statuses = statuses
	return nil
}

// Readers see either the previous file or a complete new snapshot.
func writeStatuses(path string, statuses map[string]Status) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".status-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := json.NewEncoder(tmp).Encode(statuses); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func fingerprint(env *shop.EnvironmentConfig) string {
	content, err := yaml.Marshal(env)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Overview is one environment with its remembered status, ready for display.
type Overview struct {
	Name   string
	Type   string
	Config *shop.EnvironmentConfig
	// Ready is false for untested, changed and failed environments.
	Ready   bool
	Limited bool
	// LastTest reads "2 h ago", "not tested yet" or the failure reason.
	LastTest string
	TestedAt time.Time
}

// Describe combines an environment with its remembered status.
func (s *Store) Describe(name string, env *shop.EnvironmentConfig, now time.Time) Overview {
	overview := Overview{
		Name:   name,
		Type:   env.Type,
		Config: env,
	}
	if overview.Type == "" {
		overview.Type = "local"
	}

	status, tested, changed := s.Lookup(name, env)
	switch {
	case changed:
		overview.LastTest = "changed, not tested yet"
	case !tested:
		overview.LastTest = "not tested yet"
	case !status.Ready:
		overview.TestedAt = status.TestedAt
		overview.LastTest = status.Reason
	default:
		overview.Ready, overview.Limited = true, status.Limited
		overview.TestedAt = status.TestedAt
		overview.LastTest = system.FormatAge(status.TestedAt, now)
	}

	return overview
}
