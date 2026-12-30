package verifier

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/validation"
)

func TestPrettierInvocation(t *testing.T) {
	for _, mode := range []string{"write", "dry run", "check"} {
		t.Run(mode, func(t *testing.T) {
			dryRun := mode != "write"
			fake := newFakeRuntime(func(runtime.Command) runtimetest.Reply {
				if dryRun {
					return runtimetest.Reply{
						Stdout:   "file.js\n",
						ExitCode: 1,
					}
				}
				return runtimetest.Reply{
					Stdout: "file.js 1ms\n",
				}
			})
			root := t.TempDir()
			ignorePath := filepath.Join(root, ".prettierignore")
			require.NoError(t, os.WriteFile(ignorePath, []byte("user ignore rules"), 0o644))
			config := ToolConfig{
				RootDir:           root,
				SourceDirectories: []string{root},
			}
			var result validation.ToolReport
			if mode == "check" {
				result = runCheckTool(t, fake, Prettier{}, config)
			} else {
				result = runFormatTool(t, fake, Prettier{}, config, dryRun)
			}
			require.Empty(t, result.Errors)
			arguments := fake.Only(t, "node").Args
			assert.Subset(t, options(arguments, "--ignore-path"), []string{".gitignore", ".prettierignore"})
			if dryRun {
				require.Len(t, result.Findings, 1)
				assert.Empty(t, result.ChangedFiles)
				assert.Contains(t, arguments, "--list-different")
				assert.NotContains(t, arguments, "--write")
			} else {
				assert.Empty(t, result.Findings)
				assert.Equal(t, ChangeActionFormatted, result.ChangeAction)
				assert.Equal(t, []string{"file.js"}, result.ChangedFiles)
			}
			ignore, err := os.ReadFile(ignorePath)
			require.NoError(t, err)
			assert.Equal(t, "user ignore rules", string(ignore))
			leftovers, err := filepath.Glob(filepath.Join(root, ".shopware-cli-prettier-ignore-*"))
			require.NoError(t, err)
			assert.Empty(t, leftovers)
		})
	}
}

func TestPrettierCheckOutcomes(t *testing.T) {
	for _, scenario := range []struct {
		name, output string
		code         int
		failed       bool
	}{
		{
			name: "clean",
		},
		{
			name:   "execution failure",
			output: "diagnostic",
			code:   2,
			failed: true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeRuntime(func(runtime.Command) runtimetest.Reply {
				return runtimetest.Reply{
					Stdout:   scenario.output,
					ExitCode: scenario.code,
				}
			})
			root := t.TempDir()
			result := runCheckTool(t, fake, Prettier{}, ToolConfig{
				RootDir:           root,
				SourceDirectories: []string{root},
			})
			assert.Equal(t, scenario.failed, len(result.Errors) > 0)
			assert.Empty(t, result.Findings)
			if scenario.failed {
				assert.Equal(t, scenario.output, result.Errors[0].Stdout)
			}
		})
	}
}

func TestPHPStanInvocation(t *testing.T) {
	for _, scenario := range []struct {
		name, stdout, stderr string
		code                 int
		failed, skipped      bool
		findings             int
	}{
		{"findings", `{"files":{"file.php":{"messages":[{"line":2,"message":"problem","identifier":"test"}]}},"errors":[]}`, "progress", 1, false, false, 1},
		{"configuration error", `{"files":{},"errors":["invalid configuration"]}`, "", 1, true, false, 0},
		{"no matching files", "No files found to analyse", "", 1, false, true, 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeRuntime(func(runtime.Command) runtimetest.Reply {
				return runtimetest.Reply{
					Stdout:   scenario.stdout,
					Stderr:   scenario.stderr,
					ExitCode: scenario.code,
				}
			})
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte("{}"), 0o644))
			installedDir := filepath.Join(root, "vendor", "composer")
			require.NoError(t, os.MkdirAll(installedDir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(installedDir, "installed.json"), []byte(`{"packages":[{"name":"shopware/core","version":"6.7.1.0"}]}`), 0o644))
			result := runCheckTool(t, fake, PhpStan{}, ToolConfig{
				RootDir:           root,
				SourceDirectories: []string{root},
				IsProject:         true,
			})
			assert.Equal(t, scenario.failed, len(result.Errors) > 0)
			assert.Equal(t, scenario.skipped, result.SkipReason != "")
			assert.Len(t, result.Findings, scenario.findings)
			assert.Equal(t, "Shopware 6.7.1.0", result.Note)
			assert.Equal(t, "6.7.1.0", tracking.CommandTags()[tracking.TagCheckedShopwareVersion])
		})
	}
}

func TestPHPStanExtensionBaseline(t *testing.T) {
	root := t.TempDir()
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		if command.Name == "composer" {
			fakeComposerInstall(t, command.Dir, "6.6.0.0")
			return runtimetest.Reply{}
		}
		return runtimetest.Reply{
			Stdout: `{"files":{},"errors":[]}`,
		}
	})
	require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{"require":{"shopware/core":"^6.6"}}`), 0o644))
	localVendor := filepath.Join(root, "vendor", "composer")
	require.NoError(t, os.MkdirAll(localVendor, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(localVendor, "installed.json"), []byte(`{"packages":[{"name":"shopware/core","version":"6.7.1.0"}]}`), 0o644))
	configFile := filepath.Join(root, "phpstan.neon.dist")
	require.NoError(t, os.WriteFile(configFile, []byte("parameters:\n    level: 5\n"), 0o644))

	result := runCheckTool(t, fake, PhpStan{}, ToolConfig{
		RootDir:           root,
		SourceDirectories: []string{root},
		CheckAgainst:      CheckAgainstLowest,
	})

	require.Empty(t, result.Errors)
	assert.Equal(t, "Shopware 6.6.0.0 (lowest)", result.Note)
	assert.Equal(t, "6.6.0.0", tracking.CommandTags()[tracking.TagCheckedShopwareVersion])
	assert.Equal(t, CheckAgainstLowest, tracking.CommandTags()[tracking.TagCheckAgainst])
	workDir := filepath.Join(root, "var/cache/shopware-cli", "composer-lowest")
	phpstan := fake.Only(t, "php")
	assert.Equal(t, []string{filepath.Join(workDir, "vendor/autoload.php")}, options(phpstan.Args, "--autoload-file"))
	assert.Equal(t, []string{configFile}, options(phpstan.Args, "--configuration"))
	assert.Equal(t, workDir, phpstan.Dir)
}

func TestPHPStanNextMajor(t *testing.T) {
	for _, scenario := range []string{"bundled config", "custom config", "missing ruleset", "project custom config"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			tools := filepath.Join(t.TempDir(), "tools with spaces")
			isProject := scenario == "project custom config"
			var includes string
			fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
				if command.Name == "composer" {
					if slices.Contains(command.Args, "--prefer-lowest") {
						return runtimetest.Reply{
							ExitCode: 99,
						}
					}
					fakeComposerInstall(t, command.Dir, "6.7.14.0")
					return runtimetest.Reply{}
				}
				// The generated configuration only exists while PHPStan runs.
				for _, config := range options(command.Args, "--configuration") {
					content, err := os.ReadFile(config)
					if err != nil {
						return runtimetest.Reply{
							ExitCode: 99,
						}
					}
					includes = string(content)
				}
				return runtimetest.Reply{
					Stdout: `{"files":{},"errors":[]}`,
				}
			})
			require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{}`), 0o644))
			if isProject {
				installedDir := filepath.Join(root, "vendor", "composer")
				require.NoError(t, os.MkdirAll(installedDir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "autoload.php"), nil, 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(installedDir, "installed.json"), []byte(`{"packages":[{"name":"shopware/core","version":"6.7.14.0"}]}`), 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(root, "composer.lock"), []byte(`{"packages":[{"name":"shopware/core","version":"6.7.12.0"}]}`), 0o644))
			}
			baseConfig := filepath.Join(tools, "php", "configs", "phpstan.neon")
			if scenario == "custom config" || isProject {
				baseConfig = filepath.Join(root, "phpstan.neon.dist")
			}
			const baseContents = "parameters:\n    level: 5\n"
			require.NoError(t, os.MkdirAll(filepath.Dir(baseConfig), 0o755))
			require.NoError(t, os.WriteFile(baseConfig, []byte(baseContents), 0o644))
			ruleset := filepath.Join(tools, "php", "vendor", "shopwarelabs", "phpstan-shopware", "future-compatibility.neon")
			if scenario != "missing ruleset" {
				require.NoError(t, os.MkdirAll(filepath.Dir(ruleset), 0o755))
				require.NoError(t, os.WriteFile(ruleset, nil, 0o644))
			}

			result := runCheckTool(t, fake, PhpStan{}, ToolConfig{
				RootDir:           root,
				ToolDirectory:     tools,
				SourceDirectories: []string{root},
				CheckAgainst:      CheckAgainstNextMajor,
				IsProject:         isProject,
			})

			if scenario == "missing ruleset" {
				require.Len(t, result.Errors, 1)
				assert.ErrorIs(t, result.Errors[0].Err, os.ErrNotExist)
				assert.Empty(t, fake.Started("php"))
				return
			}
			require.Empty(t, result.Errors)
			assert.Equal(t, "Shopware 6.7.14.0 (next-major)", result.Note)
			assert.Equal(t, CheckAgainstNextMajor, tracking.CommandTags()[tracking.TagCheckAgainst])
			phpstan := fake.Only(t, "php")
			if isProject {
				assert.Empty(t, fake.Started("composer"))
				assert.Equal(t, root, phpstan.Dir)
				assert.Equal(t, []string{filepath.Join(root, "vendor", "autoload.php")}, options(phpstan.Args, "--autoload-file"))
			} else {
				assert.FileExists(t, filepath.Join(root, "var/cache/shopware-cli/composer-highest/vendor/autoload.php"))
			}
			assert.Equal(t, baseConfig, phpstan.Env["SHOPWARE_CLI_PHPSTAN_BASE_CONFIG"])
			assert.Equal(t, filepath.Join(tools, "php"), phpstan.Env["PHP_DIR"])
			assert.Contains(t, includes, "%env.SHOPWARE_CLI_PHPSTAN_BASE_CONFIG%")
			assert.Contains(t, includes, "%env.PHP_DIR%/vendor/shopwarelabs/phpstan-shopware/future-compatibility.neon")
			wrapper := options(phpstan.Args, "--configuration")
			require.Len(t, wrapper, 1)
			assert.NoFileExists(t, wrapper[0])
			original, err := os.ReadFile(baseConfig)
			require.NoError(t, err)
			assert.Equal(t, baseContents, string(original))
		})
	}
}

func TestPHPStanSkipsAnalysisAfterFailedDependencyRefresh(t *testing.T) {
	root := t.TempDir()
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		if command.Name == "composer" {
			return runtimetest.Reply{
				ExitCode: 1,
			}
		}
		return runtimetest.Reply{}
	})
	require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{}`), 0o644))
	// An existing cache must not be used when refreshing its dependencies fails.
	cachedVendor := filepath.Join(root, "var/cache/shopware-cli", "composer-lowest", "vendor")
	require.NoError(t, os.MkdirAll(cachedVendor, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cachedVendor, "autoload.php"), nil, 0o644))

	result := runCheckTool(t, fake, PhpStan{}, ToolConfig{
		RootDir:           root,
		SourceDirectories: []string{root},
		CheckAgainst:      CheckAgainstLowest,
	})

	require.NotEmpty(t, result.Errors)
	assert.Empty(t, result.Note)
	assert.Empty(t, fake.Started("php"))
}

func TestPHPCSFixerInvocation(t *testing.T) {
	tools := t.TempDir()
	for _, scenario := range []struct {
		name, output, stderr string
		code                 int
		failed, dryRun       bool
		findings             int
	}{
		{"write", `{"files":[{"name":"src/file.php","appliedFixers":["test"]}]}`, "", 0, false, false, 0},
		{"clean", `{"files":[]}`, "", 0, false, true, 0},
		{"dry run", `{"files":[{"name":"file.php","appliedFixers":["test"]}]}`, "", 8, false, true, 1},
		{"source syntax error", `{"files":[]}`, "invalid PHP", 4, false, true, 1},
		{"malformed report", `broken`, "diagnostic", 0, true, true, 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte("{}"), 0o644))
			fixer := filepath.Join(tools, "php", "vendor", "bin", "php-cs-fixer")
			fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
				if command.Args[0] != fixer || slices.Contains(command.Args, "--dry-run") != scenario.dryRun {
					return runtimetest.Reply{
						ExitCode: 99,
					}
				}
				return runtimetest.Reply{
					Stdout:   scenario.output,
					Stderr:   scenario.stderr,
					ExitCode: scenario.code,
				}
			})
			config := ToolConfig{
				RootDir:           root,
				ToolDirectory:     tools,
				SourceDirectories: []string{root},
			}
			result := runFormatTool(t, fake, PHPCSFixer{}, config, scenario.dryRun)
			assert.Equal(t, scenario.failed, len(result.Errors) > 0)
			assert.Len(t, result.Findings, scenario.findings)
			if scenario.dryRun {
				assert.Empty(t, result.ChangedFiles)
			} else {
				assert.Equal(t, []string{"src/file.php"}, result.ChangedFiles)
				assert.Equal(t, ChangeActionFormatted, result.ChangeAction)
				return
			}
			checked := runCheckTool(t, fake, PHPCSFixer{}, config)
			assert.Equal(t, scenario.failed, len(checked.Errors) > 0)
			assert.Equal(t, result.Findings, checked.Findings)
			if scenario.failed {
				assert.Equal(t, scenario.output, checked.Errors[0].Stdout)
				assert.Equal(t, scenario.stderr, checked.Errors[0].Stderr)
			}
		})
	}
}

func TestPHPToolsShareLowestDependenciesWithCustomConfigs(t *testing.T) {
	root := t.TempDir()
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		if command.Name == "composer" {
			fakeComposerInstall(t, command.Dir, "")
			return runtimetest.Reply{}
		}
		return runtimetest.Reply{
			Stdout: `{"files":{},"totals":{"changed_files":0,"errors":0}}`,
		}
	})
	require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{"autoload":{"psr-4":{"Acme\\":"src/"}}}`), 0o644))
	for _, name := range []string{"rector.php", "phpstan.neon"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), nil, 0o644))
	}
	cfg := ToolConfig{
		RootDir:           root,
		SourceDirectories: []string{root},
		CheckAgainst:      CheckAgainstLowest,
	}
	workDir := filepath.Join(root, "var/cache/shopware-cli/composer-lowest")
	var previousManifest []byte
	for _, name := range []string{"phpstan", "rector"} {
		t.Run(name, func(t *testing.T) {
			if name == "phpstan" {
				require.Empty(t, runCheckTool(t, fake, PhpStan{}, cfg).Errors)
			} else {
				require.Empty(t, runFixTool(t, fake, Rector{}, cfg).Errors)
			}
			started := fake.Started("php")
			require.NotEmpty(t, started)
			tool := started[len(started)-1]
			assert.Equal(t, []string{filepath.Join(workDir, "vendor/autoload.php")}, options(tool.Args, "--autoload-file"))
			assert.Equal(t, workDir, tool.Dir)
			manifest, err := os.ReadFile(filepath.Join(workDir, "composer.json"))
			require.NoError(t, err)
			assert.Contains(t, string(manifest), filepath.Join(root, "src"))
			if previousManifest != nil {
				assert.JSONEq(t, string(previousManifest), string(manifest))
			}
			previousManifest = manifest
		})
	}
}
