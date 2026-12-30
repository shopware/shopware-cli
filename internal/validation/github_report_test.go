package validation

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureOutputSafe drains the pipe concurrently so large reports do not fill
// the OS pipe buffer and block the writer.
func captureOutputSafe(fn func()) string {
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	os.Stdout = w
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	fn()
	if err := w.Close(); err != nil {
		panic(err)
	}
	os.Stdout = oldStdout
	<-done
	return buf.String()
}

func githubAnnotations(output string) []string {
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "::error ") || strings.HasPrefix(line, "::warning ") {
			lines = append(lines, line)
		}
	}
	return lines
}

// A failing tool can produce one ToolError per diagnostic, each carrying the
// entire subprocess output. Those must not become file-less annotations (which
// attach to `.github` and exhaust the 10-annotation-per-step limit), and the
// repeated capture must be printed once.
func TestGitHubReportKeepsAnnotationBudgetForFindings(t *testing.T) {
	sharedOutput := strings.Repeat("phpstan diagnostic line\n", 160) // ~3.8 KB
	toolErrors := make([]ToolError, 17)
	for i := range toolErrors {
		toolErrors[i] = ToolError{
			Err:     fmt.Errorf("cannot complete phpstan analysis: error %d", i),
			Command: []string{"phpstan", "analyse"},
			Dir:     "/project",
			Stdout:  sharedOutput,
			Stderr:  "warning from phpstan",
		}
	}
	tools := []ToolReport{{
		ToolResult: ToolResult{Name: "phpstan", HasFindings: true, Errors: toolErrors},
		Findings: []CheckResult{
			{Path: "src/a.php", Line: 1, Severity: SeverityError, Identifier: "phpstan/one", Message: "first finding"},
			{Path: "src/b.php", Line: 2, Severity: SeverityError, Identifier: "phpstan/two", Message: "second finding"},
			{Path: "src/c.php", Line: 3, Severity: SeverityError, Identifier: "phpstan/three", Message: "third finding"},
			{Path: "src/d.php", Line: 4, Severity: SeverityWarning, Identifier: "phpstan/four", Message: "fourth finding"},
		},
	}}

	stdout := captureOutputSafe(func() {
		assert.ErrorIs(t, ReportTools(tools, "github", "Checkers"), ErrToolReportFailed)
	})

	annotations := githubAnnotations(stdout)
	require.Len(t, annotations, 4, "only real findings should become annotations")
	for _, line := range annotations {
		assert.Contains(t, line, "file=")
		assert.Contains(t, line, "title=")
		assert.NotContains(t, line, "::error title=")
	}
	assert.Contains(t, stdout, "::group::Tool failure: phpstan")
	assert.Contains(t, stdout, "::endgroup::")
	for i := range toolErrors {
		assert.Contains(t, stdout, fmt.Sprintf("cannot complete phpstan analysis: error %d", i))
	}
	assert.Equal(t, 160, strings.Count(stdout, "phpstan diagnostic line"), "shared subprocess output must appear once, not once per error")
	assert.Equal(t, 1, strings.Count(stdout, "warning from phpstan"), "shared stderr must appear once")
	assert.Less(t, len(stdout), 2*len(sharedOutput), "log must not repeat the capture per error")
}

func TestGitHubReportBoundsLargeSubprocessOutput(t *testing.T) {
	large := strings.Repeat("0123456789abcdef", 16*1024) // 256 KB
	tools := []ToolReport{{ToolResult: ToolResult{Name: "php-cs-fixer", Errors: []ToolError{{
		Err:    fmt.Errorf("cannot run php-cs-fixer"),
		Stdout: large,
	}}}}}

	stdout := captureOutputSafe(func() {
		assert.ErrorIs(t, ReportTools(tools, "github", "Checkers"), ErrToolReportFailed)
	})

	assert.Contains(t, stdout, "[truncated")
	assert.Less(t, len(stdout), toolStreamLimit+4*1024, "captured output must be bounded")
}

func TestGitHubReportEscapesPropertiesAndData(t *testing.T) {
	tools := []ToolReport{{
		ToolResult: ToolResult{Name: "phpstan,tool:1%2", HasFindings: true},
		Findings: []CheckResult{{
			Path:       "src/a,b:c%d.php",
			Line:       7,
			Severity:   SeverityError,
			Identifier: "phpstan/a,b:c%d",
			Message:    "100% bad\nnew line\r",
			Tip:        "see 50% docs\nhere",
		}},
	}}

	stdout := captureOutputSafe(func() {
		assert.ErrorIs(t, ReportTools(tools, "github", "Checkers"), ErrToolReportFailed)
	})

	annotations := githubAnnotations(stdout)
	require.Len(t, annotations, 1)
	assert.Contains(t, annotations[0], "file=src/a%2Cb%3Ac%25d.php,line=7,title=phpstan/a%2Cb%3Ac%25d::")
	assert.Contains(t, annotations[0], "::100%25 bad%0Anew line%0D%0A%0ATip: see 50%25 docs%0Ahere")
	assert.False(t, strings.Contains(annotations[0], "\n"), "annotation must be a single line")
}
