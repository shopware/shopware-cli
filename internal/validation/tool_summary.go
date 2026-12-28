package validation

import (
	"fmt"
	"io"
	"strings"
)

func toolDetail(tool ToolReport) string {
	failed := len(tool.Errors) > 0
	if !failed && tool.SkipReason != "" {
		return tool.SkipReason
	}
	var details []string
	if failed {
		details = append(details, tool.Errors[0].Error())
	} else {
		errors, warnings := countSeverities(tool.Findings)
		if errors > 0 {
			details = append(details, countNoun(errors, "error"))
		}
		if warnings > 0 {
			details = append(details, countNoun(warnings, "warning"))
		}
	}
	if count := len(tool.ChangedFiles); count > 0 {
		action := tool.ChangeAction
		if action == "" {
			action = "changed"
		}
		details = append(details, countNoun(count, "file")+" "+action)
	} else if !failed && tool.ChangeAction != "" {
		details = append(details, "no changes")
	}
	if !failed && tool.Note != "" {
		details = append(details, tool.Note)
	}
	if len(details) == 0 {
		return "no findings"
	}
	return strings.Join(details, " · ")
}

func writeToolSummary(w io.Writer, tools []ToolReport, title string, markdown bool) error {
	return writeToolSummaryWithDetails(w, tools, title, markdown, true)
}

// writeToolSummaryWithDetails renders the human-readable summary. GitHub's
// reporter passes includeDetails=false because it renders tool execution
// diagnostics separately in ::group:: log blocks rather than inline.
func writeToolSummaryWithDetails(w io.Writer, tools []ToolReport, title string, markdown bool, includeDetails bool) error {
	var output strings.Builder
	if markdown {
		fmt.Fprintf(&output, "## %s\n\n```text\n", title)
	} else {
		fmt.Fprintf(&output, "%s:\n", title)
	}
	width := 0
	for _, tool := range tools {
		width = max(width, len(tool.Name))
	}
	for _, tool := range tools {
		detail := strings.Join(strings.Fields(toolDetail(tool)), " ")
		fmt.Fprintf(&output, "  %-*s  %-9s  %s\n", width, tool.Name, tool.Status(), detail)
	}
	if markdown {
		output.WriteString("```\n")
	}
	completed, failed := false, false
	var reported []CheckResult
	for _, tool := range tools {
		if tool.Status() == "skipped" {
			continue
		}
		completed = true
		failed = failed || len(tool.Errors) > 0
		if !tool.HasFindings && len(tool.Errors) == 0 {
			continue
		}
		if includeDetails {
			if markdown {
				fmt.Fprintf(&output, "\n### %s\n\n", tool.Name)
			} else {
				fmt.Fprintf(&output, "\n%s:\n", tool.Name)
			}
			appendToolErrors(&output, tool.Errors, markdown)
			if len(tool.Errors) > 0 && tool.HasFindings {
				output.WriteString("  " + incompleteFindings)
			}
		}
		reported = append(reported, tool.Findings...)
		findings := sortedFindings(tool.Findings)
		lastPath := ""
		for i, finding := range findings {
			if markdown {
				location := finding.Path
				if location == "" {
					location = "general"
				}
				if finding.Line > 0 {
					location += fmt.Sprintf(":%d", finding.Line)
				}
				fmt.Fprintf(&output, "- **%s** %s: %s (`%s`)\n", finding.Severity, location, finding.Message, finding.Identifier)
			} else {
				if i == 0 || finding.Path != lastPath {
					fmt.Fprintf(&output, "  %s\n", finding.Path)
					lastPath = finding.Path
				}
				fmt.Fprintf(&output, "    %d  %-7s  [%s]  %s\n", finding.Line, finding.Severity, finding.Identifier, finding.Message)
			}
			if finding.Tip != "" {
				fmt.Fprintf(&output, "    Tip: %s\n", finding.Tip)
			}
		}
	}
	if !completed {
		output.WriteString("\nNo tools completed; 0 problems reported\n")
	} else if !failed || len(reported) > 0 {
		errors, warnings := countSeverities(reported)
		fmt.Fprintf(&output, "\n%s\n", summaryLine(len(reported), errors, warnings))
	}
	_, err := io.WriteString(w, output.String())
	return err
}

const incompleteFindings = "Findings may be incomplete.\n"

func countSeverities(findings []CheckResult) (errors, warnings int) {
	for _, finding := range findings {
		if finding.Severity == SeverityError {
			errors++
		} else {
			warnings++
		}
	}
	return errors, warnings
}

// toolErrorDetail describes a failure for formats that embed it as plain text.
func toolErrorDetail(tool ToolReport, failure ToolError) string {
	var detail strings.Builder
	appendToolError(&detail, failure, false)
	if tool.HasFindings {
		detail.WriteString(incompleteFindings)
	}
	return detail.String()
}

// toolStreamLimit bounds a captured subprocess stream so a single noisy tool
// cannot flood the job log. Truncation happens on a line boundary.
const toolStreamLimit = 64 * 1024

func boundToolStream(content string) string {
	if len(content) <= toolStreamLimit {
		return content
	}
	cut := content[:toolStreamLimit]
	if i := strings.LastIndexByte(cut, '\n'); i >= 0 {
		cut = cut[:i]
	}
	return cut + fmt.Sprintf("\n... [truncated %d bytes of subprocess output]", len(content)-len(cut))
}

// appendToolErrors prints each distinct error message once, followed by each
// distinct subprocess capture once. Tools like PHPStan attach the entire run's
// stdout/stderr to every ToolError, so repeating them per error used to blow up
// the log without adding information.
func appendToolErrors(output *strings.Builder, failures []ToolError, markdown bool) {
	seen := make(map[string]bool, len(failures))
	for _, failure := range failures {
		fmt.Fprintf(output, "  Error: %s\n", failure)
		key := strings.Join(failure.Command, "\x00") + "\x00" + failure.Dir + "\x00" + failure.Stdout + "\x00" + failure.Stderr
		if seen[key] {
			continue
		}
		seen[key] = true
		appendToolCapture(output, failure, markdown)
	}
}

func appendToolError(output *strings.Builder, failure ToolError, markdown bool) {
	appendToolErrors(output, []ToolError{failure}, markdown)
}

func appendToolCapture(output *strings.Builder, failure ToolError, markdown bool) {
	if len(failure.Command) > 0 {
		fmt.Fprintf(output, "  Subprocess: %s\n", strings.Join(failure.Command, " "))
	}
	if failure.Dir != "" {
		fmt.Fprintf(output, "  Directory: %s\n", failure.Dir)
	}
	for _, stream := range []struct{ name, content string }{{"stdout", failure.Stdout}, {"stderr", failure.Stderr}} {
		content := neutralizeWorkflowCommands(boundToolStream(stream.content))
		if content == "" {
			continue
		}
		if markdown {
			// A longer fence keeps captured backticks inside the output block.
			fence := "```"
			for strings.Contains(content, fence) {
				fence += "`"
			}
			fmt.Fprintf(output, "\n%s:\n\n%stext\n%s\n%s\n", stream.name, fence, content, fence)
		} else {
			fmt.Fprintf(output, "\n  %s:\n    %s\n", stream.name, strings.ReplaceAll(strings.TrimRight(content, "\n"), "\n", "\n    "))
		}
	}
}
