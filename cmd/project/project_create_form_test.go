package project

import (
	"testing"

	"github.com/shyim/go-version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tui"
)

func TestResolveFormVersion(t *testing.T) {
	t.Parallel()

	t.Run("trunk selection installs the dev branch", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, shop.VersionTrunk, resolveFormVersion(shop.VersionTrunk, ""))
	})

	t.Run("trunk selection discards a stale patch version from a previous pass", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, shop.VersionTrunk, resolveFormVersion(shop.VersionTrunk, "6.6.10.0"))
	})

	t.Run("latest selection discards a stale patch version from a previous pass", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, shop.VersionLatest, resolveFormVersion(shop.VersionLatest, "6.6.10.0"))
	})

	t.Run("patch version of the selected minor group is kept", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "6.6.10.0", resolveFormVersion("6.6", "6.6.10.0"))
	})

	t.Run("empty patch selection falls back to latest", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, shop.VersionLatest, resolveFormVersion("6.6", ""))
	})
}

func TestEffectiveFormVersion(t *testing.T) {
	t.Parallel()

	t.Run("latest selection ignores a stale patch version while the form runs", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, shop.VersionLatest, effectiveFormVersion(true, shop.VersionLatest, "6.6.10.0"))
	})

	t.Run("trunk selection ignores a stale patch version while the form runs", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, shop.VersionTrunk, effectiveFormVersion(true, shop.VersionTrunk, "6.6.10.0"))
	})

	t.Run("patch version of the selected minor group is kept", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "6.6.10.0", effectiveFormVersion(true, "6.6", "6.6.10.0"))
	})

	t.Run("version passed as argument or flag is kept", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "6.6.10.0", effectiveFormVersion(false, shop.VersionLatest, "6.6.10.0"))
	})

	t.Run("switching back to latest shows the Agentic Commerce question again", func(t *testing.T) {
		t.Parallel()
		versions := []*version.Version{version.Must(version.NewVersion("6.7.17.0")), version.Must(version.NewVersion("6.6.10.0"))}
		assert.True(t, agenticCommerceSupportedFor(effectiveFormVersion(true, shop.VersionLatest, "6.6.10.0"), versions))
	})
}

func TestDockerUnavailableReason(t *testing.T) {
	t.Parallel()

	t.Run("not running", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "Docker is not running", dockerUnavailableReason([]system.MissingDependency{{Name: "Docker", Reason: "not running"}}))
	})

	t.Run("not installed", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "Docker is not installed", dockerUnavailableReason([]system.MissingDependency{{Name: "Docker", Reason: "not installed"}}))
	})
}

func TestValidateDockerChoice(t *testing.T) {
	t.Parallel()

	t.Run("docker allowed when available", func(t *testing.T) {
		t.Parallel()
		assert.NoError(t, validateDockerChoice(tui.Yes, nil))
		assert.NoError(t, validateDockerChoice(tui.No, nil))
	})

	t.Run("local php allowed when docker unavailable", func(t *testing.T) {
		t.Parallel()
		missing := []system.MissingDependency{{Name: "Docker", Reason: "not running"}}
		assert.NoError(t, validateDockerChoice(tui.No, missing))
	})

	t.Run("docker blocked when daemon not running", func(t *testing.T) {
		t.Parallel()
		missing := []system.MissingDependency{{Name: "Docker", Reason: "not running"}}
		err := validateDockerChoice(tui.Yes, missing)
		assert.Error(t, err)
	})

	t.Run("docker blocked when the compose plugin is missing", func(t *testing.T) {
		t.Parallel()
		missing := []system.MissingDependency{{Name: "Docker Compose plugin", Reason: "not installed"}}
		assert.Error(t, validateDockerChoice(tui.Yes, missing))
		assert.NoError(t, validateDockerChoice(tui.No, missing))
	})

	t.Run("docker blocked when the daemon is down and the compose plugin is missing", func(t *testing.T) {
		t.Parallel()
		missing := []system.MissingDependency{{Name: "Docker", Reason: "not running"}, {Name: "Docker Compose plugin", Reason: "not installed"}}
		assert.Error(t, validateDockerChoice(tui.Yes, missing))
		assert.NoError(t, validateDockerChoice(tui.No, missing))
	})

	t.Run("docker blocked when not installed", func(t *testing.T) {
		t.Parallel()
		missing := []system.MissingDependency{{Name: "Docker", Reason: "not installed"}}
		err := validateDockerChoice(tui.Yes, missing)
		assert.Error(t, err)
	})
}

func TestRecheckDockerChoice(t *testing.T) {
	t.Parallel()
	down := []system.MissingDependency{{Name: "Docker", Reason: "not running"}}

	t.Run("probes again when docker is chosen while unavailable", func(t *testing.T) {
		t.Parallel()
		probes := 0
		missing := recheckDockerChoice(tui.Yes, down, func() []system.MissingDependency { probes++; return nil })
		assert.Equal(t, 1, probes)
		assert.Empty(t, missing)
		assert.NoError(t, validateDockerChoice(tui.Yes, missing))
	})

	t.Run("keeps blocking while the probe still fails", func(t *testing.T) {
		t.Parallel()
		missing := recheckDockerChoice(tui.Yes, down, func() []system.MissingDependency { return down })
		assert.Error(t, validateDockerChoice(tui.Yes, missing))
	})

	t.Run("does not probe for local php or when docker was available", func(t *testing.T) {
		t.Parallel()
		probe := func() []system.MissingDependency { t.Fatal("probe must not run"); return nil }
		assert.Equal(t, down, recheckDockerChoice(tui.No, down, probe))
		assert.Empty(t, recheckDockerChoice(tui.Yes, nil, probe))
	})
}

func TestDockerUnavailableError(t *testing.T) {
	t.Parallel()

	t.Run("returns missing dependencies error", func(t *testing.T) {
		t.Parallel()
		err := dockerUnavailableError([]system.MissingDependency{{Name: "Docker", Reason: "not running", ID: "docker_not_running"}})
		var missing *system.MissingDependenciesError
		require.ErrorAs(t, err, &missing)
		assert.Equal(t, []string{"docker_not_running"}, missing.IDs())
	})
}
