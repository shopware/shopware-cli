package tracking

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShopwareVersionLookupDoesNotWait(t *testing.T) {
	enableTracking(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		lookup := StartShopwareVersion("project.console", func() string {
			<-release
			return "6.7.11.0"
		})
		synctest.Wait()
		assert.Empty(t, lookup.Ready())
		close(release)
		// The worker must finish even though its result has not been consumed.
		synctest.Wait()
		assert.Equal(t, "6.7.11.0", lookup.Ready())
	})
}

func TestShopwareVersionLookupSkipsIneligibleCommands(t *testing.T) {
	enableTracking(t)
	for _, name := range []string{"", "project", "project.create", "extension.build"} {
		lookup := StartShopwareVersion(name, func() string {
			t.Error("unexpected lookup")
			return ""
		})
		assert.Nil(t, lookup)
		assert.Empty(t, lookup.Ready())
	}
}

func TestShopwareVersionLookupRespectsDoNotTrack(t *testing.T) {
	for _, value := range []string{"", "1", "0"} {
		t.Setenv("DO_NOT_TRACK", value)
		lookup := StartShopwareVersion("project.console", func() string {
			t.Error("unexpected lookup")
			return ""
		})
		assert.Nil(t, lookup)
		assert.Empty(t, lookup.Ready())
	}
}

func TestShopwareVersionLookupRespectsUserConfig(t *testing.T) {
	enableTracking(t)
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("telemetry: false\n"), 0o600))
	t.Setenv("SHOPWARE_CLI_CONFIG", configPath)

	lookup := StartShopwareVersion("project.console", func() string {
		t.Error("unexpected lookup")
		return ""
	})
	assert.Nil(t, lookup)
}

func TestReportableShopwareVersion(t *testing.T) {
	assert.Equal(t, "6.6.0.0", ReportableShopwareVersion("6.6.0.0"))
	assert.Equal(t, "dev-trunk", ReportableShopwareVersion("dev-trunk"))
	assert.Empty(t, ReportableShopwareVersion("dev-feature-xyz"))
}

func TestShopwareVersionLookupUnavailable(t *testing.T) {
	enableTracking(t)
	synctest.Test(t, func(t *testing.T) {
		lookup := StartShopwareVersion("project.console", func() string { return "" })
		synctest.Wait()
		assert.Empty(t, lookup.Ready())
	})
}
