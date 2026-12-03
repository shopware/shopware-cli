package verifier

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/logging"
)

func TestSetupToolsFailureLogging(t *testing.T) {
	for _, failingTool := range []string{"composer", "npm"} {
		t.Run(failingTool, func(t *testing.T) {
			for _, mode := range []struct {
				name     string
				disabled bool
			}{
				{name: "enabled"},
				{name: "disabled", disabled: true},
			} {
				t.Run(mode.name, func(t *testing.T) {
					t.Setenv("SHOPWARE_CLI_CACHE_DIR", t.TempDir())
					t.Setenv("SHOPWARE_CLI_TOOLS_DIR", "")
					useFakeRuntime(t, func(command runtime.Command) fakeReply {
						switch command.Name {
						case failingTool:
							return fakeReply{Stdout: "Dependency install diagnostic", ExitCode: 7}
						case "php":
							return fakeReply{Stdout: "PHP 8.2.0 (cli)"}
						case "node":
							return fakeReply{Stdout: "v20.0.0"}
						}
						return fakeReply{}
					})

					core, logs := observer.New(zap.InfoLevel)
					ctx := logging.WithLogger(t.Context(), zap.New(core).Sugar())
					if mode.disabled {
						ctx = logging.DisableLogger(ctx)
					}

					err := SetupTools(ctx, newTestExecutor(), "logging-test")
					var exitError *runtime.ExitError
					require.ErrorAs(t, err, &exitError)
					assert.Equal(t, 7, exitError.Code)

					if mode.disabled {
						assert.Empty(t, logs.All())
					} else {
						entries := logs.FilterMessage("Dependency install diagnostic").All()
						require.Len(t, entries, 1)
						assert.Equal(t, zap.ErrorLevel, entries[0].Level)
					}
				})
			}
		})
	}
}

func TestSetupToolsRejectsOldRuntimes(t *testing.T) {
	for name, versions := range map[string]struct{ php, node string }{
		"PHP":     {php: "PHP 8.1.30 (cli)", node: "v20.0.0"},
		"Node.js": {php: "PHP 8.2.0 (cli)", node: "v18.20.0"},
	} {
		t.Run(name, func(t *testing.T) {
			cache := t.TempDir()
			t.Setenv("SHOPWARE_CLI_CACHE_DIR", cache)
			t.Setenv("SHOPWARE_CLI_TOOLS_DIR", "")
			fake := useFakeRuntime(t, func(command runtime.Command) fakeReply {
				switch command.Name {
				case "php":
					return fakeReply{Stdout: versions.php}
				case "node":
					return fakeReply{Stdout: versions.node}
				}
				return fakeReply{}
			})

			err := SetupTools(logging.DisableLogger(t.Context()), newTestExecutor(), "old-runtime")

			assert.Error(t, err)
			assert.Empty(t, fake.started("composer"))
			assert.Empty(t, fake.started("npm"))
			assert.NoDirExists(t, filepath.Join(cache, "tools", "old-runtime"))
		})
	}
}
