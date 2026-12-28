package verifier

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/validation"
)

func TestRunToolsRetainsIndependentResults(t *testing.T) {
	root := t.TempDir()
	failure := errors.New("cannot finish analysis")
	all := ToolList[Tool]{testTool{
		name: "failed",
	}, testTool{
		name: "completed",
	}, testTool{
		name: "excluded",
	}, testTool{
		name: "inapplicable",
	}}
	selected, skipped, err := SelectTools(all, "", "excluded", "checkers", false)
	require.NoError(t, err)
	results := RunTools(t.Context(), newTestExecutor(), selected, skipped, ToolConfig{
		RootDir: root,
		ValidationIgnores: []validation.ToolConfigIgnore{{
			Identifier: "ignored",
		}},
	}, nil, func(tool Tool, execution *ToolExecution) ToolSummary {
		switch tool.Name() {
		case "failed":
			execution.Fail(&ToolError{
				Err:    failure,
				Stdout: "partial",
				Stderr: "diagnostic",
			})
			execution.AddFindings([]validation.CheckResult{
				{
					Path:       filepath.Join(root, "src/file.php"),
					Severity:   validation.SeverityError,
					Identifier: "kept",
				},
				{
					Severity:   validation.SeverityError,
					Identifier: "ignored",
				},
			}...)
			execution.AddFindings(validation.CheckResult{
				Identifier: "ignored",
			})
			return ToolSummary{}
		case "inapplicable":
			return ToolSummary{
				SkipReason: "no sources",
			}
		default:
			execution.AddFindings(validation.CheckResult{
				Identifier: "ignored",
			})
			return ToolSummary{
				Note: "finished",
			}
		}
	})
	require.Len(t, results, 4)
	slices.SortFunc(results, func(a, b validation.ToolReport) int { return cmp.Compare(a.Name, b.Name) })
	for _, result := range results {
		assert.Equal(t, len(result.Findings) > 0, result.HasFindings, result.Name)
	}
	assert.Equal(t, "completed", results[0].Name)
	assert.Equal(t, "completed", results[0].Status())
	assert.Empty(t, results[0].Findings)
	assert.False(t, results[0].HasFindings)
	assert.Equal(t, "excluded", results[1].Name)
	assert.NotEmpty(t, results[1].SkipReason)
	assert.Equal(t, "failed", results[2].Name)
	assert.True(t, results[2].HasFindings)
	assert.ErrorIs(t, results[2].Errors[0], failure)
	assert.Equal(t, "partial", results[2].Errors[0].Stdout)
	assert.Equal(t, "diagnostic", results[2].Errors[0].Stderr)
	require.Len(t, results[2].Findings, 1)
	assert.Equal(t, "src/file.php", results[2].Findings[0].Path)
	assert.Equal(t, "inapplicable", results[3].Name)
	assert.Equal(t, "skipped", results[3].Status())
}

func TestRunToolsCollectsConcurrentFindings(t *testing.T) {
	directories := []string{"first", "second", "third"}
	results := RunTools(t.Context(), newTestExecutor(), ToolList[Tool]{testTool{
		name: "one",
	}, testTool{
		name: "two",
	}}, nil, ToolConfig{
		ValidationIgnores: []validation.ToolConfigIgnore{{
			Identifier: "ignored",
		}},
	}, nil, func(tool Tool, execution *ToolExecution) ToolSummary {
		runDirectories(t.Context(), directories, func(directory string) {
			execution.AddFindings(
				validation.CheckResult{
					Identifier: tool.Name() + "/" + directory,
				},
				validation.CheckResult{
					Identifier: "ignored",
				},
			)
		})
		return ToolSummary{}
	})
	require.Len(t, results, 2)
	for _, result := range results {
		assert.True(t, result.HasFindings)
		assert.Empty(t, result.Errors)
		assert.ElementsMatch(t, []validation.CheckResult{
			{
				Identifier: result.Name + "/first",
			},
			{
				Identifier: result.Name + "/second",
			},
			{
				Identifier: result.Name + "/third",
			},
		}, result.Findings)
	}
}

func TestRunToolsFinalizesAfterCleanup(t *testing.T) {
	var output bytes.Buffer
	failure := errors.New("cannot clean up temporary files")
	results := RunTools(t.Context(), newTestExecutor(), ToolList[Tool]{testTool{
		name: "test",
	}}, nil, ToolConfig{}, &Progress{
		output: &output,
	}, func(_ Tool, execution *ToolExecution) ToolSummary {
		defer execution.Fail(&ToolError{
			Err: failure,
		})
		execution.AddFindings(validation.CheckResult{
			Identifier: "kept",
		})
		return ToolSummary{
			Note: "partial work",
		}
	})
	require.Len(t, results, 1)
	assert.Len(t, results[0].Findings, 1)
	assert.True(t, results[0].HasFindings)
	assert.Equal(t, "partial work", results[0].Note)
	require.Len(t, results[0].Errors, 1)
	assert.ErrorIs(t, results[0].Errors[0], failure)
	assert.Contains(t, output.String(), "Failed test")
	assert.NotContains(t, output.String(), "Finished test")
}

func TestRunToolsReportsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	results := RunTools(ctx, newTestExecutor(), ToolList[Tool]{testTool{
		name: "test",
	}}, nil, ToolConfig{}, nil, func(_ Tool, execution *ToolExecution) ToolSummary {
		execution.AddChangedFiles("file.php")
		cancel()
		return ToolSummary{
			SkipReason: "no sources",
		}
	})
	require.Len(t, results, 1)
	assert.Equal(t, "failed", results[0].Status())
	assert.Empty(t, results[0].SkipReason)
	assert.Equal(t, []string{"file.php"}, results[0].ChangedFiles)
	require.Len(t, results[0].Errors, 1)
	assert.ErrorIs(t, results[0].Errors[0], context.Canceled)
}

func TestRunToolsDoesNotDuplicateReportedCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	results := RunTools(ctx, newTestExecutor(), ToolList[Tool]{testTool{
		name: "test",
	}}, nil, ToolConfig{}, nil, func(_ Tool, execution *ToolExecution) ToolSummary {
		cancel()
		execution.Fail(&ToolError{
			Err: errors.Join(errors.New("interrupted validation"), ctx.Err()),
		})
		return ToolSummary{}
	})
	require.Len(t, results, 1)
	require.Len(t, results[0].Errors, 1)
	assert.ErrorIs(t, results[0].Errors[0], context.Canceled)
}

func TestRunToolsIgnoresSkipReasonAfterFindingsOrFailures(t *testing.T) {
	results := RunTools(t.Context(), newTestExecutor(), ToolList[Tool]{testTool{
		name: "findings",
	}, testTool{
		name: "ignored",
	}, testTool{
		name: "failed",
	}}, nil, ToolConfig{
		ValidationIgnores: []validation.ToolConfigIgnore{{
			Identifier: "ignored",
		}},
	}, nil, func(tool Tool, execution *ToolExecution) ToolSummary {
		switch tool.Name() {
		case "findings":
			execution.AddFindings(validation.CheckResult{
				Identifier: "kept",
				Severity:   validation.SeverityError,
			})
		case "ignored":
			execution.AddFindings(validation.CheckResult{
				Identifier: "ignored",
				Severity:   validation.SeverityError,
			})
		case "failed":
			execution.Fail(&ToolError{
				Err: errors.New("cannot run test"),
			})
		}
		return ToolSummary{
			SkipReason: "no sources",
		}
	})
	require.Len(t, results, 3)
	assert.Equal(t, "completed", results[0].Status())
	assert.True(t, results[0].HasFindings)
	assert.Equal(t, "skipped", results[1].Status(), "only ignored findings must not prevent a skip")
	assert.False(t, results[1].HasFindings)
	assert.Equal(t, "failed", results[2].Status())
	assert.Empty(t, results[2].SkipReason)
}

func TestRunToolsSetsCommandTags(t *testing.T) {
	// Only the counts matter here, so the extensions can stay empty.
	RunTools(t.Context(), newTestExecutor(), ToolList[Tool]{testTool{
		name: "test",
	}}, nil, ToolConfig{
		Extensions:        make([]extension.Extension, 2),
		SourceDirectories: []string{"a", "b", "c"},
		AdminDirectories:  []string{"a"},
	}, nil, func(_ Tool, _ *ToolExecution) ToolSummary {
		return ToolSummary{}
	})

	tags := tracking.CommandTags()
	assert.Equal(t, "2", tags[tracking.TagExtensionCount])
	assert.Equal(t, "3", tags[tracking.TagSourceDirCount])
	assert.Equal(t, "1", tags[tracking.TagAdminDirCount])
	assert.Equal(t, "0", tags[tracking.TagStorefrontDirCount])
}

func TestRunToolsSetsCPUTags(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	RunTools(t.Context(), newTestExecutor(), ToolList[Tool]{testTool{
		name: "test",
	}}, nil, ToolConfig{}, nil, func(_ Tool, execution *ToolExecution) ToolSummary {
		// A busy loop uses measurable CPU time, a process that cannot start adds none.
		execution.Run(t.Context(), OperationCheck, execution.Runner().Command("sh", "-c", "i=0; while [ $i -lt 100000 ]; do i=$((i+1)); done"))
		execution.Run(t.Context(), OperationCheck, execution.Runner().Command("/missing-executable"))
		return ToolSummary{}
	})

	tags := tracking.CommandTags()
	assert.Equal(t, strconv.Itoa(runtime.NumCPU()), tags[tracking.TagCPUCount])
	cpu, err := strconv.ParseInt(tags[tracking.TagCPUMS], 10, 64)
	require.NoError(t, err)
	assert.Positive(t, cpu)
}

func TestRunToolsLeavesOutCPUTimeWithoutChildCPUTime(t *testing.T) {
	original := cpuTimeCoversChildren
	t.Cleanup(func() { cpuTimeCoversChildren = original })
	cpuTimeCoversChildren = false
	t.Setenv("DO_NOT_TRACK", "1")
	// The collector is shared between tests, so a marker shows whether RunTools sets cpu_ms.
	tracking.SetCommandTag(tracking.TagCPUMS, "marker")

	RunTools(t.Context(), newTestExecutor(), ToolList[Tool]{testTool{
		name: "test",
	}}, nil, ToolConfig{}, nil, func(_ Tool, execution *ToolExecution) ToolSummary {
		execution.Run(t.Context(), OperationCheck, execution.Runner().Command("sh", "-c", "exit 0"))
		return ToolSummary{}
	})

	tags := tracking.CommandTags()
	assert.Equal(t, "marker", tags[tracking.TagCPUMS])
	assert.Equal(t, strconv.Itoa(runtime.NumCPU()), tags[tracking.TagCPUCount])
}

func TestRunToolsCollectsChangedFiles(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(root, alias))
	failure := errors.New("cannot clean up")
	tools := ToolList[Tool]{testTool{
		name: "completed",
	}, testTool{
		name: "failed",
	}, testTool{
		name: "empty-failed",
	}, testTool{
		name: "skipped",
	}}
	reports := RunTools(t.Context(), newTestExecutor(), tools, nil, ToolConfig{
		RootDir: alias,
		ValidationIgnores: []validation.ToolConfigIgnore{{
			Identifier: "ignored",
		}},
	}, nil, func(tool Tool, execution *ToolExecution) ToolSummary {
		summary := ToolSummary{
			Note:         "context",
			ChangeAction: ChangeActionFixed,
			SkipReason:   "no sources",
		}
		if tool.Name() == "skipped" {
			return summary
		}
		if tool.Name() != "completed" {
			defer execution.Fail(&ToolError{
				Err: failure,
			})
		}
		if tool.Name() == "empty-failed" {
			return summary
		}
		file := tool.Name() + "/a.php"
		// Sources need not still exist, as with successful XML conversion.
		runDirectories(t.Context(), []string{filepath.Join(root, file), filepath.Join(alias, file), "./" + file}, func(path string) {
			execution.AddChangedFiles(path, "", " ")
			execution.AddFindings(validation.CheckResult{
				Path:       path,
				Identifier: "ignored",
			})
		})
		defer execution.AddChangedFiles(tool.Name() + "/b.php")
		return summary
	})
	for _, report := range reports {
		assert.False(t, report.HasFindings)
		assert.Empty(t, report.Findings)
		switch report.Name {
		case "skipped":
			assert.Equal(t, "skipped", report.Status())
			assert.Empty(t, report.ChangedFiles)
			assert.Equal(t, "context", report.Note)
		case "empty-failed":
			assert.Equal(t, "failed", report.Status())
			assert.Empty(t, report.ChangedFiles)
			assert.Equal(t, "context", report.Note)
		default:
			assert.Empty(t, report.SkipReason)
			assert.Equal(t, report.Name, report.Status())
			assert.Equal(t, []string{report.Name + "/a.php", report.Name + "/b.php"}, report.ChangedFiles)
			assert.Equal(t, "context", report.Note)
			assert.Equal(t, ChangeActionFixed, report.ChangeAction)
		}
	}
}
