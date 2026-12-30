package verifier

import (
	"fmt"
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

func setupRector(t *testing.T, handle func(runtime.Command) runtimetest.Reply, directories ...string) (*runtimetest.Runtime, string, []string) {
	t.Helper()
	fake := newFakeRuntime(handle)
	root, paths := setupRectorProject(t, directories...)
	return fake, root, paths
}

func setupRectorProject(t *testing.T, directories ...string) (string, []string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte("{}"), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(root, "vendor"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "rector.php"), []byte("<?php"), 0o644))
	paths := make([]string, 0, len(directories))
	for _, directory := range directories {
		fullPath := filepath.Join(root, directory)
		require.NoError(t, os.MkdirAll(fullPath, 0o755))
		paths = append(paths, fullPath)
	}
	return root, paths
}

// rectorResponder answers a write pass with write and a dry run with dryRun.
func rectorResponder(write, dryRun runtimetest.Reply) func(runtime.Command) runtimetest.Reply {
	return func(command runtime.Command) runtimetest.Reply {
		if slices.Contains(command.Args, "--dry-run") {
			return dryRun
		}
		return write
	}
}

func TestRectorFixReportsAppliedChangesWithoutVerification(t *testing.T) {
	fake, root, directories := setupRector(t, rectorResponder(
		runtimetest.Reply{
			Stdout: `{"totals":{"changed_files":1,"errors":0},"file_diffs":[{"file":"src/file.php","diff":"diff","applied_rectors":["TestRector"]}],"changed_files":["src/file.php"]}`,
		},
		runtimetest.Reply{
			Stdout:   "unexpected verification",
			ExitCode: 3,
		},
	), "src")

	result := runFixTool(t, fake, Rector{}, ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: directories,
	})
	require.Empty(t, result.Errors)
	assert.Empty(t, result.Findings)
	assert.Equal(t, "custom rules from rector.php", result.Note)
	assert.Equal(t, []string{"src/file.php"}, result.ChangedFiles)
	arguments := fake.Only(t, "php").Args
	assert.Equal(t, []string{"json"}, options(arguments, "--output-format"))
	assert.Contains(t, arguments, "--no-ansi")
	assert.Contains(t, arguments, "--no-progress-bar")
	assert.NotContains(t, arguments, "--dry-run")
	assert.NotContains(t, arguments, "--clear-cache")
	assert.Contains(t, arguments, "process")
	assert.Equal(t, []string{filepath.Join(root, "rector.php")}, options(arguments, "--config"))
	assert.Equal(t, []string{filepath.Join(root, "vendor/autoload.php")}, options(arguments, "--autoload-file"))
}

func TestRectorFixCleanInputRunsOnce(t *testing.T) {
	fake, root, directories := setupRector(t, rectorResponder(
		runtimetest.Reply{
			Stdout: `{"totals":{"changed_files":0,"errors":0}}`,
		},
		runtimetest.Reply{
			Stdout:   "unexpected verification",
			ExitCode: 3,
		},
	), "src")

	result := runFixTool(t, fake, Rector{}, ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: directories,
	})
	assert.Empty(t, result.Errors)
	assert.Empty(t, result.Findings)
	assert.Equal(t, "custom rules from rector.php", result.Note)
	arguments := fake.Only(t, "php").Args
	assert.Contains(t, arguments, "process")
	assert.NotContains(t, arguments, "--dry-run")
}

func TestRectorFixAppliesChangesAndRetainsManualFindings(t *testing.T) {
	fake, root, directories := setupRector(t, func(command runtime.Command) runtimetest.Reply {
		if slices.Contains(command.Args, "--dry-run") {
			return runtimetest.Reply{
				ExitCode: 3,
			}
		}
		file := filepath.Join(command.Dir, "src", "fixed.php")
		source, err := os.ReadFile(file)
		assert.NoError(t, err)
		changed, files := 0, ""
		if string(source) == "<?php // old\n" {
			writeTestFile(t, file, "<?php // new\n")
			changed, files = 1, `,"changed_files":["src/fixed.php"]`
		}
		return runtimetest.Reply{
			Stdout:   fmt.Sprintf(`{"totals":{"changed_files":%d,"errors":1}%s,"errors":[{"file":"src/broken.php","line":8,"message":"Syntax error"}]}`, changed, files),
			ExitCode: 1,
		}
	}, "src")
	fixed := filepath.Join(root, "src", "fixed.php")
	broken := filepath.Join(root, "src", "broken.php")
	require.NoError(t, os.WriteFile(fixed, []byte("<?php // old\n"), 0o600))
	require.NoError(t, os.WriteFile(broken, []byte("<?php invalid\n"), 0o600))
	config := ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: directories,
	}
	for _, changed := range []int{1, 0} {
		result := runFixTool(t, fake, Rector{}, config)
		assert.Empty(t, result.Errors)
		assert.Equal(t, "custom rules from rector.php", result.Note)
		assert.Len(t, result.ChangedFiles, changed)
		assert.ElementsMatch(t, []validation.CheckResult{{
			Path:       "src/broken.php",
			Line:       8,
			Message:    "Syntax error",
			Severity:   validation.SeverityError,
			Identifier: "rector/error",
		}}, result.Findings)
		contents, err := os.ReadFile(fixed)
		require.NoError(t, err)
		assert.Equal(t, "<?php // new\n", string(contents))
		contents, err = os.ReadFile(broken)
		require.NoError(t, err)
		assert.Equal(t, "<?php invalid\n", string(contents))
	}
	assert.Len(t, fake.Started("php"), 2)
}

func TestRectorFixReportsErrorsAndRejectsInvalidReports(t *testing.T) {
	for _, scenario := range []struct {
		name, output string
		exit         int
	}{
		{"reported processing error", `{"totals":{"changed_files":0,"errors":1},"errors":[{"message":"broken configuration","caused_by":"TestRector"}]}`, 1},
		{"internal file error", `{"totals":{"changed_files":0,"errors":1},"errors":[{"message":"internal failure","file":"/tools/vendor/rector/Worker.php","line":3}]}`, 1},
		{"source-located system error", `{"totals":{"changed_files":0,"errors":1},"errors":[{"message":"System error: rule crashed","file":"src/file.php","line":3}]}`, 1},
		{"source-located autoload error", `{"totals":{"changed_files":0,"errors":1},"errors":[{"message":"Analyze error: missing class","file":"src/file.php"}]}`, 1},
		{"rule-caused syntax error", `{"totals":{"changed_files":0,"errors":1},"errors":[{"message":"Syntax error in generated code","file":"src/file.php","caused_by":"TestRector"}]}`, 1},
		{"malformed json", "not json", 0},
		{"missing totals", `{}`, 0},
		{"null report", "null", 0},
		{"missing errors count", `{"totals":{"changed_files":0}}`, 0},
		{"inconsistent changed count", `{"totals":{"changed_files":2,"errors":0},"file_diffs":[{"file":"src/file.php","diff":"diff","applied_rectors":["TestRector"]}]}`, 0},
		{"inconsistent path-only changed count", `{"totals":{"changed_files":2,"errors":0},"changed_files":["src/file.php"]}`, 0},
		{"empty changed path", `{"totals":{"changed_files":1,"errors":0},"changed_files":[""]}`, 0},
		{"inconsistent error count", `{"totals":{"changed_files":0,"errors":1}}`, 0},
		{"incomplete diff", `{"totals":{"changed_files":1,"errors":0},"file_diffs":[{"file":"src/file.php"}]}`, 0},
		{"empty error", `{"totals":{"changed_files":0,"errors":1},"errors":[{}]}`, 0},
		{"empty report", "[]", 0},
		{"fatal process error", "partial", 2},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake, root, directories := setupRector(t, rectorResponder(
				runtimetest.Reply{
					Stdout:   scenario.output,
					Stderr:   "diagnostic",
					ExitCode: scenario.exit,
				},
				runtimetest.Reply{},
			), "src")
			result := runFixTool(t, fake, Rector{}, ToolConfig{
				IsProject:         true,
				RootDir:           root,
				SourceDirectories: directories,
			})
			require.NotEmpty(t, result.Errors)
			assert.Empty(t, result.Findings)
			assert.Equal(t, scenario.output, result.Errors[0].Stdout)
			assert.Equal(t, "diagnostic", result.Errors[0].Stderr)
			assert.Equal(t, root, result.Errors[0].Dir)
			assert.NotContains(t, fake.Only(t, "php").Args, "--dry-run")
		})
	}
}

func TestRectorFixRetainsFindingsFromSuccessfulSibling(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte("{}"), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(root, "vendor"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "rector.php"), []byte("<?php"), 0o644))
	good, bad := filepath.Join(root, "good"), filepath.Join(root, "bad")
	require.NoError(t, os.Mkdir(good, 0o755))
	require.NoError(t, os.Mkdir(bad, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(good, "broken.php"), []byte("<?php invalid\n"), 0o644))
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		switch {
		case slices.Contains(command.Args, "--dry-run"):
			return runtimetest.Reply{
				ExitCode: 3,
			}
		case slices.Contains(command.Args, bad):
			return runtimetest.Reply{
				Stdout:   `{"totals":{"changed_files":0,"errors":1},"errors":[{"message":"broken","file":"bad.php","line":1,"caused_by":"BadRector"}]}`,
				ExitCode: 1,
			}
		}
		return runtimetest.Reply{
			Stdout:   `{"totals":{"changed_files":1,"errors":1},"changed_files":["good/fixed.php"],"errors":[{"message":"Syntax error","file":"good/broken.php","line":2}]}`,
			ExitCode: 1,
		}
	})
	result := runFixTool(t, fake, Rector{}, ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: []string{good, bad},
	})
	require.Len(t, result.Errors, 1)
	assert.Contains(t, result.Errors[0].Stdout, "BadRector")
	assert.Equal(t, "custom rules from rector.php", result.Note)
	assert.Equal(t, []string{"good/fixed.php"}, result.ChangedFiles)
	assert.ElementsMatch(t, []validation.CheckResult{{
		Path:       "good/broken.php",
		Line:       2,
		Message:    "Syntax error",
		Severity:   validation.SeverityError,
		Identifier: "rector/error",
	}}, result.Findings)
	commands := fake.Started("php")
	assert.Len(t, commands, 2)
	for _, command := range commands {
		assert.NotContains(t, command.Args, "--dry-run")
	}
}

func TestRectorUnexplainedExitDoesNotClaimNoChanges(t *testing.T) {
	const output = `{"totals":{"changed_files":0,"errors":0}}`
	fake, root, directories := setupRector(t, rectorResponder(runtimetest.Reply{
		Stdout:   output,
		ExitCode: 1,
	}, runtimetest.Reply{}), "src")
	result := runFixTool(t, fake, Rector{}, ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: directories,
	})
	require.Len(t, result.Errors, 1)
	assert.Equal(t, output, result.Errors[0].Stdout)
	assert.Empty(t, result.Findings)
	assert.Equal(t, "custom rules from rector.php", result.Note)
}

func TestRectorFixReportsSourceErrors(t *testing.T) {
	fake, root, directories := setupRector(t, rectorResponder(
		runtimetest.Reply{
			Stdout:   `{"totals":{"changed_files":0,"errors":1},"errors":[{"file":"src/broken.php","line":8,"message":"Syntax error, unexpected ':'"}]}`,
			ExitCode: 1,
		},
		runtimetest.Reply{},
	), "src")
	require.NoError(t, os.WriteFile(filepath.Join(root, "src", "broken.php"), []byte("<?php :"), 0o644))
	result := runFixTool(t, fake, Rector{}, ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: directories,
	})
	require.Empty(t, result.Errors)
	require.Len(t, result.Findings, 1)
	assert.Equal(t, validation.CheckResult{
		Path:       "src/broken.php",
		Line:       8,
		Message:    "Syntax error, unexpected ':'",
		Severity:   validation.SeverityError,
		Identifier: "rector/error",
	}, result.Findings[0])
	assert.Equal(t, "completed", result.Status())
	assert.NotContains(t, fake.Only(t, "php").Args, "--dry-run")
}

func TestRectorSourceErrorsThroughSymlinkedRoot(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		mode := "fix"
		if dryRun {
			mode = "dry run"
		}
		for _, location := range []string{"relative", "root alias", "resolved", "outside sources"} {
			t.Run(mode+"/"+location, func(t *testing.T) {
				root, _ := setupRectorProject(t, "src", "other")
				require.NoError(t, os.WriteFile(filepath.Join(root, "src", "broken.php"), []byte("<?php invalid"), 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(root, "other", "broken.php"), []byte("<?php invalid"), 0o644))
				resolved, err := filepath.EvalSymlinks(root)
				require.NoError(t, err)
				alias := filepath.Join(t.TempDir(), "project")
				require.NoError(t, os.Symlink(resolved, alias))

				file := "src/broken.php"
				switch location {
				case "root alias":
					file = filepath.Join(alias, "src", "broken.php")
				case "resolved":
					file = filepath.Join(resolved, "src", "broken.php")
				case "outside sources":
					file = filepath.Join(alias, "other", "broken.php")
				}
				report := `{"totals":{"changed_files":0,"errors":1},"errors":[{"file":"` + file + `","line":8,"message":"Syntax error"}]}`
				reply := runtimetest.Reply{
					Stdout:   report,
					ExitCode: 1,
				}
				fake := newFakeRuntime(rectorResponder(reply, reply))
				result := runFixToolWithDryRun(t, fake, Rector{}, ToolConfig{
					IsProject:         true,
					RootDir:           alias,
					SourceDirectories: []string{filepath.Join(resolved, "src")},
				}, dryRun)

				if location == "outside sources" {
					require.Len(t, result.Errors, 1)
					assert.Equal(t, report, result.Errors[0].Stdout)
					assert.Empty(t, result.Findings)
					return
				}
				assert.Empty(t, result.Errors)
				assert.ElementsMatch(t, []validation.CheckResult{{
					Path:       "src/broken.php",
					Line:       8,
					Message:    "Syntax error",
					Severity:   validation.SeverityError,
					Identifier: "rector/error",
				}}, result.Findings)
			})
		}
	}
}

func TestRectorFixWithoutDiffs(t *testing.T) {
	fake, root, directories := setupRector(t, rectorResponder(
		runtimetest.Reply{
			Stdout: `{"totals":{"changed_files":1,"errors":0},"changed_files":["src/file.php"]}`,
		},
		runtimetest.Reply{
			Stdout: `{"totals":{"changed_files":0,"errors":0}}`,
		},
	), "src")
	result := runFixTool(t, fake, Rector{}, ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: directories,
	})
	require.Empty(t, result.Errors)
	assert.Empty(t, result.Findings)
	assert.Equal(t, "custom rules from rector.php", result.Note)
	assert.Equal(t, []string{"src/file.php"}, result.ChangedFiles)
	arguments := fake.Only(t, "php").Args
	assert.NotContains(t, arguments, "--dry-run")
	assert.Contains(t, arguments, "process")
}

func TestRectorSyntaxErrorsOutsideSourcesRemainFailures(t *testing.T) {
	for _, file := range []string{"src-other/broken.php", "src/../other/broken.php", "../outside.php"} {
		t.Run(file, func(t *testing.T) {
			fake, root, directories := setupRector(t, rectorResponder(
				runtimetest.Reply{
					Stdout:   `{"totals":{"changed_files":0,"errors":1},"errors":[{"file":"` + file + `","line":8,"message":"Syntax error"}]}`,
					Stderr:   "diagnostic",
					ExitCode: 1,
				},
				runtimetest.Reply{},
			), "src")
			result := runFixTool(t, fake, Rector{}, ToolConfig{
				IsProject:         true,
				RootDir:           root,
				SourceDirectories: directories,
			})
			require.Len(t, result.Errors, 1)
			assert.Empty(t, result.Findings)
			assert.Contains(t, result.Errors[0].Stdout, file)
			assert.Equal(t, "diagnostic", result.Errors[0].Stderr)
		})
	}
}

func TestRectorPreservesComposerFilesAfterFix(t *testing.T) {
	for _, lockExists := range []bool{false, true} {
		name := "without lock"
		if lockExists {
			name = "with lock"
		}
		t.Run(name, func(t *testing.T) {
			fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
				if command.Name == "composer" {
					writeTestFile(t, filepath.Join(command.Dir, "composer.json"), "changed")
					writeTestFile(t, filepath.Join(command.Dir, "composer.lock"), "generated")
					fakeComposerInstall(t, command.Dir, "")
					return runtimetest.Reply{}
				}
				if _, err := os.Stat(filepath.Join(command.Dir, "composer.lock")); err != nil {
					return runtimetest.Reply{
						ExitCode: 3,
					}
				}
				return runtimetest.Reply{
					Stdout: `{"totals":{"changed_files":0,"errors":0}}`,
				}
			})
			root := t.TempDir()
			manifest := filepath.Join(root, "composer.json")
			lock := filepath.Join(root, "composer.lock")
			require.NoError(t, os.WriteFile(manifest, []byte("{}"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(root, "rector.php"), []byte("<?php"), 0o644))
			if lockExists {
				require.NoError(t, os.WriteFile(lock, []byte("original"), 0o644))
			}
			result := runFixTool(t, fake, Rector{}, ToolConfig{
				RootDir:           root,
				SourceDirectories: []string{root},
			})
			assert.Empty(t, result.Errors)
			assert.Empty(t, result.Findings)
			assert.Equal(t, "custom rules from rector.php", result.Note)
			contents, err := os.ReadFile(manifest)
			require.NoError(t, err)
			assert.Equal(t, "{}", string(contents))
			if lockExists {
				contents, err := os.ReadFile(lock)
				require.NoError(t, err)
				assert.Equal(t, "original", string(contents))
			} else {
				_, err := os.Stat(lock)
				assert.ErrorIs(t, err, os.ErrNotExist)
			}
		})
	}
}

func TestRectorDryRunPreservesOutsideRootPaths(t *testing.T) {
	fake, root, directories := setupRector(t, rectorResponder(
		runtimetest.Reply{
			Stdout: `{"totals":{"changed_files":0,"errors":0}}`,
		},
		runtimetest.Reply{
			Stdout:   `{"totals":{"changed_files":1,"errors":0},"changed_files":["../shared/file.php"]}`,
			ExitCode: 2,
		},
	), "src")
	result := runFixToolWithDryRun(t, fake, Rector{}, ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: directories,
	}, true)
	assert.Empty(t, result.Errors)
	assert.ElementsMatch(t, []validation.CheckResult{{
		Path:       filepath.Join(filepath.Dir(root), "shared", "file.php"),
		Line:       1,
		Message:    "Rector changes are required. Run fix without dry-run to apply them.",
		Severity:   validation.SeverityError,
		Identifier: "rector/change",
	}}, result.Findings)
}

func TestRectorFixDryRunDoesNotWrite(t *testing.T) {
	fake, root, directories := setupRector(t, func(command runtime.Command) runtimetest.Reply {
		switch {
		case !slices.Contains(command.Args, "--dry-run"):
			writeTestFile(t, filepath.Join(command.Dir, "src", "file.php"), "changed")
			return runtimetest.Reply{
				ExitCode: 3,
			}
		case !slices.Contains(command.Args, "--clear-cache"):
			return runtimetest.Reply{
				Stdout: `{"totals":{"changed_files":0,"errors":0}}`,
			}
		}
		return runtimetest.Reply{
			Stdout:   `{"totals":{"changed_files":1,"errors":0},"file_diffs":[{"file":"src/file.php","diff":"proposed diff","applied_rectors":["ExampleRector"]}]}`,
			ExitCode: 2,
		}
	}, "src")
	file := filepath.Join(root, "src", "file.php")
	require.NoError(t, os.WriteFile(file, []byte("<?php // unchanged\n"), 0o600))
	config := ToolConfig{
		IsProject:         true,
		RootDir:           root,
		SourceDirectories: directories,
	}
	for range 2 {
		result := runFixToolWithDryRun(t, fake, Rector{}, config, true)
		assert.Empty(t, result.Errors)
		assert.Equal(t, "custom rules from rector.php", result.Note)
		assert.ElementsMatch(t, []validation.CheckResult{{
			Path:       "src/file.php",
			Line:       1,
			Message:    "Rector changes are required. Run fix without dry-run to apply them.",
			Severity:   validation.SeverityError,
			Identifier: "rector/ExampleRector",
		}}, result.Findings)
		contents, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Equal(t, "<?php // unchanged\n", string(contents))
	}
}

func TestRectorFixDryRunOutcomes(t *testing.T) {
	for _, scenario := range []struct {
		name, output string
		exit         int
		failed       bool
		findings     []validation.CheckResult
	}{
		{
			name:   "clean",
			output: `{"totals":{"changed_files":0,"errors":0}}`,
		},
		{
			name:   "pending changes alongside syntax error",
			exit:   1,
			output: `{"totals":{"changed_files":1,"errors":1},"changed_files":["src/file.php"],"errors":[{"file":"src/broken.php","line":8,"message":"Syntax error"}]}`,
			findings: []validation.CheckResult{
				{
					Path:       "src/file.php",
					Line:       1,
					Severity:   validation.SeverityError,
					Identifier: "rector/change",
					Message:    "Rector changes are required. Run fix without dry-run to apply them.",
				},
				{
					Path:       "src/broken.php",
					Line:       8,
					Severity:   validation.SeverityError,
					Identifier: "rector/error",
					Message:    "Syntax error",
				},
			},
		},
		{
			name:   "fatal report",
			output: "broken",
			exit:   1,
			failed: true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake, root, directories := setupRector(t, rectorResponder(
				runtimetest.Reply{
					Stdout:   "Write pass must not run",
					Stderr:   "diagnostic",
					ExitCode: 3,
				},
				runtimetest.Reply{
					Stdout:   scenario.output,
					Stderr:   "diagnostic",
					ExitCode: scenario.exit,
				},
			), "src")
			require.NoError(t, os.WriteFile(filepath.Join(root, "src", "broken.php"), []byte("<?php :"), 0o644))
			result := runFixToolWithDryRun(t, fake, Rector{}, ToolConfig{
				IsProject:         true,
				RootDir:           root,
				SourceDirectories: directories,
			}, true)
			assert.Equal(t, scenario.failed, len(result.Errors) > 0)
			assert.ElementsMatch(t, scenario.findings, result.Findings)
			assert.Equal(t, "custom rules from rector.php", result.Note)
			if scenario.failed {
				require.Len(t, result.Errors, 1)
				assert.Equal(t, scenario.output, result.Errors[0].Stdout)
				assert.Equal(t, "diagnostic", result.Errors[0].Stderr)
			}
			assert.Contains(t, fake.Only(t, "php").Args, "--dry-run")
		})
	}
}

func TestRectorPreservesComposerFilesOnPreparationFailure(t *testing.T) {
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		writeTestFile(t, filepath.Join(command.Dir, "composer.json"), "changed")
		writeTestFile(t, filepath.Join(command.Dir, "composer.lock"), "generated")
		return runtimetest.Reply{
			Stderr:   "installation failed",
			ExitCode: 1,
		}
	})
	root := t.TempDir()
	manifest := []byte(`{"require":{"shopware/core":"*"}}`)
	lock := []byte("original lock")
	require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), manifest, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "composer.lock"), lock, 0o644))
	result := runFixTool(t, fake, Rector{}, ToolConfig{
		RootDir:            root,
		SourceDirectories:  []string{root},
		MinShopwareVersion: "6.7.0.0",
	})
	require.NotEmpty(t, result.Errors)
	assert.Equal(t, "installation failed", result.Errors[0].Stderr)
	actualManifest, err := os.ReadFile(filepath.Join(root, "composer.json"))
	require.NoError(t, err)
	assert.Equal(t, manifest, actualManifest)
	actualLock, err := os.ReadFile(filepath.Join(root, "composer.lock"))
	require.NoError(t, err)
	assert.Equal(t, lock, actualLock)
}

func TestRectorDependenciesAndReporting(t *testing.T) {
	for _, scenario := range []struct {
		name                                             string
		localVendor, customConfig, project, fail, dryRun bool
	}{
		{
			name: "standalone extension",
		},
		{
			name:         "extension with local vendor and custom config",
			localVendor:  true,
			customConfig: true,
		},
		{
			name:        "project",
			localVendor: true,
			project:     true,
		},
		{
			name: "rector failure",
			fail: true,
		},
		{
			name:        "extension dry run",
			localVendor: true,
			dryRun:      true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
				if command.Name == "composer" {
					fakeComposerInstall(t, command.Dir, "6.7.0.0")
					return runtimetest.Reply{}
				}
				reply := runtimetest.Reply{
					Stdout: `{"totals":{"changed_files":0,"errors":0}}`,
				}
				if scenario.fail {
					reply.ExitCode = 1
				}
				return reply
			})
			root := t.TempDir()
			manifest := []byte(`{"require":{"shopware/core":"~6.7"}}`)
			lock := []byte("original lockfile")
			require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), manifest, 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(root, "composer.lock"), lock, 0o644))
			if scenario.localVendor {
				require.NoError(t, os.MkdirAll(filepath.Join(root, "vendor/composer"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(root, "vendor/autoload.php"), []byte("original autoloader"), 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(root, "vendor/composer/installed.json"), []byte(`{"packages":[{"name":"shopware/core","version":"6.7.15.1"}]}`), 0o644))
			}
			if scenario.customConfig {
				require.NoError(t, os.WriteFile(filepath.Join(root, "rector.php"), []byte("<?php"), 0o644))
			}
			tools := t.TempDir()
			cfg := ToolConfig{
				RootDir:            root,
				ToolDirectory:      tools,
				SourceDirectories:  []string{root},
				MinShopwareVersion: "6.7.0.0",
				CheckAgainst:       CheckAgainstHighest,
				IsProject:          scenario.project,
			}
			result := runFixToolWithDryRun(t, fake, Rector{}, cfg, scenario.dryRun)
			assert.Equal(t, scenario.fail, len(result.Errors) > 0)
			workDir := filepath.Join(root, "var/cache/shopware-cli/composer-lowest")
			note := "Shopware 6.7.0.0 (lowest); bundled rules for Shopware 6.7"
			expectedConfig := filepath.Join(tools, "php/vendor/frosh/shopware-rector/config/shopware-6.7.0.php")
			if scenario.project {
				workDir = root
				note = "Shopware 6.7.15.1; bundled rules for Shopware 6.7"
				assert.Empty(t, fake.Started("composer"))
			} else {
				composer := fake.Only(t, "composer")
				assert.Contains(t, composer.Args, "--prefer-lowest")
				assert.Equal(t, "0", composer.Env["COMPOSER_POLICY_ADVISORIES_BLOCK"])
			}
			if scenario.customConfig {
				expectedConfig = filepath.Join(root, "rector.php")
				note = "Shopware 6.7.0.0 (lowest); custom rules from rector.php"
			}
			assert.Equal(t, note, result.Note)
			checkedVersion := "6.7.0.0"
			if scenario.project {
				checkedVersion = "6.7.15.1"
			}
			assert.Equal(t, checkedVersion, tracking.CommandTags()[tracking.TagCheckedShopwareVersion])
			if !scenario.project {
				assert.Equal(t, CheckAgainstLowest, tracking.CommandTags()[tracking.TagCheckAgainst])
			}
			rector := fake.Only(t, "php")
			assert.Equal(t, scenario.dryRun, slices.Contains(rector.Args, "--dry-run"))
			assert.Equal(t, []string{expectedConfig}, options(rector.Args, "--config"))
			assert.Equal(t, []string{filepath.Join(workDir, "vendor/autoload.php")}, options(rector.Args, "--autoload-file"))
			assert.Equal(t, workDir, rector.Dir)
			for name, expected := range map[string][]byte{"composer.json": manifest, "composer.lock": lock} {
				actual, err := os.ReadFile(filepath.Join(root, name))
				require.NoError(t, err)
				assert.Equal(t, expected, actual)
			}
			if scenario.localVendor {
				autoload, err := os.ReadFile(filepath.Join(root, "vendor/autoload.php"))
				require.NoError(t, err)
				assert.Equal(t, "original autoloader", string(autoload))
			} else {
				assert.NoDirExists(t, filepath.Join(root, "vendor"))
			}
		})
	}
}

func TestRectorExtensionReportsCachedPaths(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		name := "fix"
		if dryRun {
			name = "dry run"
		}
		t.Run(name, func(t *testing.T) {
			fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
				if command.Name == "composer" {
					fakeComposerInstall(t, command.Dir, "")
					return runtimetest.Reply{}
				}
				return runtimetest.Reply{
					Stdout:   `{"totals":{"changed_files":1,"errors":1},"changed_files":["../../../../src/changed.php"],"errors":[{"file":"../../../../src/broken.php","message":"Syntax error","line":2}]}`,
					ExitCode: 1,
				}
			})
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte("{}"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(root, "rector.php"), []byte("<?php"), 0o644))
			source := filepath.Join(root, "src")
			require.NoError(t, os.Mkdir(source, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(source, "changed.php"), []byte("<?php"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(source, "broken.php"), []byte("<?php :"), 0o644))
			result := runFixToolWithDryRun(t, fake, Rector{}, ToolConfig{
				RootDir:           root,
				SourceDirectories: []string{source},
			}, dryRun)
			require.Empty(t, result.Errors)
			expected := []validation.CheckResult{{
				Path:       "src/broken.php",
				Line:       2,
				Message:    "Syntax error",
				Severity:   validation.SeverityError,
				Identifier: "rector/error",
			}}
			if dryRun {
				expected = append(expected, validation.CheckResult{
					Path:       "src/changed.php",
					Line:       1,
					Message:    "Rector changes are required. Run fix without dry-run to apply them.",
					Severity:   validation.SeverityError,
					Identifier: "rector/change",
				})
			} else {
				assert.Len(t, result.ChangedFiles, 1)
			}
			assert.ElementsMatch(t, expected, result.Findings)
		})
	}
}
