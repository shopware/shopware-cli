package verifier

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/local"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/runtimetest"
	"github.com/shopware/shopware-cli/internal/validation"
)

func TestESLintReportsFindingsAndFailures(t *testing.T) {
	for _, scenario := range []struct {
		name, output, stderr string
		code                 int
		changed              int
		failed               bool
		findings             []validation.CheckResult
	}{
		{
			name:    "clean",
			output:  `[{"filePath":"file.js","messages":[]}]`,
			changed: 0,
		},
		{
			name:    "fixed",
			output:  `[{"filePath":"file.js","messages":[],"output":"const value = 1;"}]`,
			changed: 1,
		},
		{
			name:    "fixed empty output",
			output:  `[{"filePath":"file.js","messages":[],"output":""}]`,
			changed: 1,
		},
		{
			name:    "remaining error",
			output:  `[{"filePath":"file.js","messages":[{"ruleId":"no-undef","severity":2,"message":"Unknown variable","line":2}],"output":"fixed code"}]`,
			stderr:  "warning on stderr",
			code:    1,
			changed: 1,
			findings: []validation.CheckResult{{
				Path:       "administration/file.js",
				Line:       2,
				Message:    "Unknown variable",
				Severity:   validation.SeverityError,
				Identifier: "eslint/no-undef",
			}},
		},
		{
			name:    "remaining warning",
			output:  `[{"filePath":"file.js","messages":[{"ruleId":"no-unused-vars","severity":1,"message":"Unused variable","line":1}]}]`,
			changed: 0,
			findings: []validation.CheckResult{{
				Path:       "administration/file.js",
				Line:       1,
				Message:    "Unused variable",
				Severity:   validation.SeverityWarning,
				Identifier: "eslint/no-unused-vars",
			}},
		},
		{
			name:    "syntax error",
			output:  `[{"filePath":"file.js","messages":[{"ruleId":null,"severity":2,"fatal":true,"message":"Parsing error","line":3}]}]`,
			code:    1,
			changed: 0,
			findings: []validation.CheckResult{{
				Path:       "administration/file.js",
				Line:       3,
				Message:    "Parsing error",
				Severity:   validation.SeverityError,
				Identifier: "eslint/diagnostic",
			}},
		},
		{
			name:   "empty failure",
			output: "[]",
			code:   1,
			failed: true,
		},
		{
			name:   "invalid output",
			output: "not json",
			stderr: "diagnostic",
			failed: true,
		},
		{
			name:   "missing output",
			failed: true,
		},
		{
			name:   "null report",
			output: "null",
			failed: true,
		},
		{
			name:   "empty file result",
			output: "[{}]",
			failed: true,
		},
		{
			name:   "null file result",
			output: "[null]",
			failed: true,
		},
		{
			name:   "missing messages",
			output: `[{"filePath":"file.js"}]`,
			failed: true,
		},
		{
			name:   "missing file path",
			output: `[{"messages":[]}]`,
			failed: true,
		},
		{
			name:   "null diagnostic",
			output: `[{"filePath":"file.js","messages":[null]}]`,
			code:   1,
			failed: true,
		},
		{
			name:   "empty diagnostic",
			output: `[{"filePath":"file.js","messages":[{}]}]`,
			code:   1,
			failed: true,
		},
		{
			name:   "missing severity",
			output: `[{"filePath":"file.js","messages":[{"message":"problem"}]}]`,
			code:   1,
			failed: true,
		},
		{
			name:   "invalid severity",
			output: `[{"filePath":"file.js","messages":[{"severity":3,"message":"problem"}]}]`,
			code:   1,
			failed: true,
		},
		{
			name:   "empty diagnostic message",
			output: `[{"filePath":"file.js","messages":[{"severity":2,"message":" "}]}]`,
			code:   1,
			failed: true,
		},
		{
			name:   "configuration error",
			stderr: "invalid configuration",
			code:   2,
			failed: true,
		},
	} {
		for _, fix := range []bool{false, true} {
			mode := "check"
			if fix {
				mode = "fix"
			}
			t.Run(mode+"/"+scenario.name, func(t *testing.T) {
				root := t.TempDir()
				directory := filepath.Join(root, "administration")
				require.NoError(t, os.Mkdir(directory, 0o755))
				filePath, err := json.Marshal(filepath.Join(directory, "file.js"))
				require.NoError(t, err)
				output := strings.ReplaceAll(scenario.output, `"file.js"`, string(filePath))
				fake := newFakeRuntime(func(runtime.Command) runtimetest.Reply {
					return runtimetest.Reply{
						Stdout:   output,
						Stderr:   scenario.stderr,
						ExitCode: scenario.code,
					}
				})
				config := ToolConfig{
					RootDir:          root,
					AdminDirectories: []string{directory},
				}
				var result validation.ToolReport
				changed := 0
				if fix {
					result = runFixTool(t, fake, Eslint{}, config)
					changed = scenario.changed
				} else {
					result = runCheckTool(t, fake, Eslint{}, config)
				}
				assert.Equal(t, scenario.failed, len(result.Errors) > 0)
				assert.ElementsMatch(t, scenario.findings, result.Findings)
				assert.Equal(t, len(scenario.findings) > 0, result.HasFindings)
				assert.Empty(t, result.Note)
				assert.Len(t, result.ChangedFiles, changed)
				if scenario.failed {
					require.Len(t, result.Errors, 1)
					assert.Equal(t, output, result.Errors[0].Stdout)
					assert.Equal(t, scenario.stderr, result.Errors[0].Stderr)
					assert.Equal(t, directory, result.Errors[0].Dir)
					assert.NotEmpty(t, result.Errors[0].Command)
				}
			})
		}
	}
}

func TestESLintCheckReportsProblemsWithoutFixing(t *testing.T) {
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		if slices.Contains(command.Args, "--fix") {
			return runtimetest.Reply{
				ExitCode: 2,
			}
		}
		return runtimetest.Reply{
			Stdout:   fmt.Sprintf(`[{"filePath":"%s/file.js","messages":[{"ruleId":"no-undef","severity":2,"message":"Unknown variable","line":2}]}]`, command.Dir),
			ExitCode: 1,
		}
	})
	root := t.TempDir()
	result := runCheckTool(t, fake, Eslint{}, ToolConfig{
		RootDir:          root,
		AdminDirectories: []string{root},
	})
	assert.Empty(t, result.Errors)
	assert.Empty(t, result.Note)
	assert.True(t, result.HasFindings)
	assert.ElementsMatch(t, []validation.CheckResult{{
		Path:       "file.js",
		Line:       2,
		Message:    "Unknown variable",
		Severity:   validation.SeverityError,
		Identifier: "eslint/no-undef",
	}}, result.Findings)
}

func TestESLintFixDryRunReportsFindingsWithoutWriting(t *testing.T) {
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		if slices.Contains(command.Args, "--fix") {
			return runtimetest.Reply{
				ExitCode: 2,
			}
		}
		return runtimetest.Reply{
			Stdout:   fmt.Sprintf(`[{"filePath":"%s/file.js","messages":[{"ruleId":"no-var","severity":2,"message":"Unexpected var","line":1},{"ruleId":"no-undef","severity":2,"message":"Unknown variable","line":2}]}]`, command.Dir),
			ExitCode: 1,
		}
	})
	root := t.TempDir()
	file := filepath.Join(root, "file.js")
	require.NoError(t, os.WriteFile(file, []byte("const value = 1;\n"), 0o600))
	result := runFixToolWithDryRun(t, fake, Eslint{}, ToolConfig{
		RootDir:          root,
		AdminDirectories: []string{root},
	}, true)
	assert.Empty(t, result.Errors)
	assert.Empty(t, result.Note)
	assert.True(t, result.HasFindings)
	assert.ElementsMatch(t, []validation.CheckResult{{
		Path:       "file.js",
		Line:       1,
		Message:    "Unexpected var",
		Severity:   validation.SeverityError,
		Identifier: "eslint/no-var",
	}, {
		Path:       "file.js",
		Line:       2,
		Message:    "Unknown variable",
		Severity:   validation.SeverityError,
		Identifier: "eslint/no-undef",
	}}, result.Findings)
	contents, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "const value = 1;\n", string(contents))
}

func TestESLintFixDryRunCleanAndFatalResults(t *testing.T) {
	for _, scenario := range []struct {
		name, output string
		code         int
		failed       bool
	}{
		{
			name:   "clean",
			output: `[{"filePath":"%s/file.js","messages":[]}]`,
		},
		{
			name:   "fatal",
			output: "invalid report",
			failed: true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			file := filepath.Join(root, "file.js")
			require.NoError(t, os.WriteFile(file, []byte("unchanged\n"), 0o600))
			fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
				if slices.Contains(command.Args, "--fix") {
					return runtimetest.Reply{
						ExitCode: 2,
					}
				}
				return runtimetest.Reply{
					Stdout:   strings.ReplaceAll(scenario.output, "%s", root),
					ExitCode: scenario.code,
				}
			})
			result := runFixToolWithDryRun(t, fake, Eslint{}, ToolConfig{
				RootDir:          root,
				AdminDirectories: []string{root},
			}, true)
			assert.Equal(t, scenario.failed, len(result.Errors) > 0)
			assert.Empty(t, result.Findings)
			assert.Empty(t, result.Note)
			if scenario.failed {
				require.Len(t, result.Errors, 1)
				assert.Equal(t, scenario.output, result.Errors[0].Stdout)
				assert.Empty(t, result.Errors[0].Stderr)
				assert.Equal(t, root, result.Errors[0].Dir)
				assert.NotEmpty(t, result.Errors[0].Command)
			}
			contents, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Equal(t, "unchanged\n", string(contents))
		})
	}
}

// eslintChangedFile reports one fixed file in the working directory.
func eslintChangedFile(command runtime.Command) runtimetest.Reply {
	return runtimetest.Reply{
		Stdout: fmt.Sprintf(`[{"filePath":"%s/file.js","messages":[],"output":"changed"}]`, command.Dir),
	}
}

func TestESLintFixCountsOverlappingDirectoriesOnce(t *testing.T) {
	fake := newFakeRuntime(eslintChangedFile)
	root := t.TempDir()
	result := runFixTool(t, fake, Eslint{}, ToolConfig{
		RootDir:          root,
		AdminDirectories: []string{root, root},
	})
	assert.Len(t, result.ChangedFiles, 1)
	assert.Empty(t, result.Errors)
	assert.Empty(t, result.Findings)
}

func TestESLintFixAppliesChangesAndBecomesClean(t *testing.T) {
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		if !slices.Contains(command.Args, "--format=json") {
			return runtimetest.Reply{
				Stdout: "Human-readable output",
			}
		}
		file := filepath.Join(command.Dir, "file.js")
		source, err := os.ReadFile(file)
		assert.NoError(t, err)
		if slices.Contains(command.Args, "--fix") && string(source) == "let value = 1;\n" {
			writeTestFile(t, file, "const value = 1;\n")
			return runtimetest.Reply{
				Stdout: fmt.Sprintf(`[{"filePath":"%s","messages":[],"output":"const value = 1;\n"}]`, file),
			}
		}
		return runtimetest.Reply{
			Stdout: fmt.Sprintf(`[{"filePath":"%s","messages":[]}]`, file),
		}
	})
	root := t.TempDir()
	file := filepath.Join(root, "file.js")
	require.NoError(t, os.WriteFile(file, []byte("let value = 1;\n"), 0o600))
	config := ToolConfig{
		RootDir:          root,
		AdminDirectories: []string{root},
	}

	first := runFixTool(t, fake, Eslint{}, config)
	assert.Empty(t, first.Errors)
	assert.Empty(t, first.Findings)
	assert.False(t, first.HasFindings)
	assert.Len(t, first.ChangedFiles, 1)
	assert.Equal(t, []string{"file.js"}, first.ChangedFiles)
	contents, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "const value = 1;\n", string(contents))

	second := runFixTool(t, fake, Eslint{}, config)
	assert.Empty(t, second.Errors)
	assert.Empty(t, second.Findings)
	assert.Empty(t, second.Note)
	assert.Empty(t, second.ChangedFiles)
}

func TestESLintFixCombinesAdministrationAndStorefrontChanges(t *testing.T) {
	fake := newFakeRuntime(eslintChangedFile)
	root := t.TempDir()
	admin, storefront := filepath.Join(root, "administration"), filepath.Join(root, "storefront")
	require.NoError(t, os.Mkdir(admin, 0o755))
	require.NoError(t, os.Mkdir(storefront, 0o755))
	result := runFixTool(t, fake, Eslint{}, ToolConfig{
		RootDir:               root,
		AdminDirectories:      []string{admin},
		StorefrontDirectories: []string{storefront},
	})
	assert.Empty(t, result.Errors)
	assert.Empty(t, result.Findings)
	assert.Len(t, result.ChangedFiles, 2)
}

func TestESLintFixRetainsPartialFindings(t *testing.T) {
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		if filepath.Base(command.Dir) == "bad" {
			return runtimetest.Reply{
				Stdout:   "broken",
				Stderr:   "diagnostic",
				ExitCode: 2,
			}
		}
		return runtimetest.Reply{
			Stdout:   fmt.Sprintf(`[{"filePath":"%s/file.js","messages":[{"ruleId":"no-undef","severity":2,"message":"Unknown variable","line":2}],"output":"fixed code"}]`, command.Dir),
			ExitCode: 1,
		}
	})
	root := t.TempDir()
	good, bad := filepath.Join(root, "good"), filepath.Join(root, "bad")
	require.NoError(t, os.Mkdir(good, 0o755))
	require.NoError(t, os.Mkdir(bad, 0o755))
	result := runFixTool(t, fake, Eslint{}, ToolConfig{
		RootDir:          root,
		AdminDirectories: []string{good, bad},
	})
	require.Len(t, result.Errors, 1)
	assert.ElementsMatch(t, []validation.CheckResult{{
		Path:       "good/file.js",
		Line:       2,
		Message:    "Unknown variable",
		Severity:   validation.SeverityError,
		Identifier: "eslint/no-undef",
	}}, result.Findings)
	assert.Equal(t, "broken", result.Errors[0].Stdout)
	assert.Equal(t, "diagnostic", result.Errors[0].Stderr)
	assert.Equal(t, bad, result.Errors[0].Dir)
	assert.Len(t, result.ChangedFiles, 1)
	assert.Equal(t, []string{"good/file.js"}, result.ChangedFiles)
}

func TestESLintFixRetainsValidDiagnosticsInMalformedReport(t *testing.T) {
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		return runtimetest.Reply{
			Stdout:   fmt.Sprintf(`[{"filePath":"%s/file.js","messages":[null,{"ruleId":"no-unused-vars","severity":1,"message":"Unused variable","line":2}]}]`, command.Dir),
			ExitCode: 1,
		}
	})
	root := t.TempDir()
	result := runFixTool(t, fake, Eslint{}, ToolConfig{
		RootDir:          root,
		AdminDirectories: []string{root},
	})
	require.Len(t, result.Errors, 1)
	assert.ElementsMatch(t, []validation.CheckResult{{
		Path:       "file.js",
		Line:       2,
		Message:    "Unused variable",
		Severity:   validation.SeverityWarning,
		Identifier: "eslint/no-unused-vars",
	}}, result.Findings)
	assert.True(t, result.HasFindings)
	assert.Empty(t, result.Note)
}

func TestESLintFixRetainsValidFilesInMalformedReport(t *testing.T) {
	fake := newFakeRuntime(func(command runtime.Command) runtimetest.Reply {
		return runtimetest.Reply{
			Stdout:   fmt.Sprintf(`[null,{"filePath":"%s/file.js","messages":[{"ruleId":"no-undef","severity":2,"message":"Unknown variable","line":2}],"output":"changed"}]`, command.Dir),
			ExitCode: 1,
		}
	})
	root := t.TempDir()
	result := runFixTool(t, fake, Eslint{}, ToolConfig{
		RootDir:          root,
		AdminDirectories: []string{root},
	})
	require.Len(t, result.Errors, 1)
	assert.ElementsMatch(t, []validation.CheckResult{{
		Path:       "file.js",
		Line:       2,
		Message:    "Unknown variable",
		Severity:   validation.SeverityError,
		Identifier: "eslint/no-undef",
	}}, result.Findings)
	assert.True(t, result.HasFindings)
	assert.Len(t, result.ChangedFiles, 1)
	assert.Equal(t, []string{"file.js"}, result.ChangedFiles)
}

func TestESLintMissingExecutableReportsFailure(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	result := runFixTool(t, local.New(), Eslint{}, ToolConfig{
		RootDir:          root,
		AdminDirectories: []string{root},
	})
	require.Len(t, result.Errors, 1)
	assert.Error(t, result.Errors[0].Err)
	assert.Equal(t, root, result.Errors[0].Dir)
	assert.Empty(t, result.Findings)
	assert.False(t, result.HasFindings)
	assert.Empty(t, result.Note)
}
