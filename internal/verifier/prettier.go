package verifier

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shopware/shopware-cli/internal/validation"
)

type PrettierOutput struct {
	Files []PrettierOutputFile
}

type PrettierOutputFile struct {
	Path string
	// Time holds the time required to process the file in milliseconds
	Time      int
	Unchanged bool
}

const ignoredPaths = `
Resources/app/administration/.tmp/**
Resources/app/storefront/dist/**
Resources/public/**
Resources/store/**
Resources/**/vendor/**
dist/**
package-lock.json
`

type Prettier struct{}

func (p Prettier) Name() string {
	return "prettier"
}

func (p Prettier) Check(ctx context.Context, config ToolConfig, execution *ToolExecution) ToolSummary {
	return p.Format(ctx, config, execution, true)
}

func (p Prettier) Format(ctx context.Context, config ToolConfig, execution *ToolExecution, dryRun bool) ToolSummary {
	if len(config.SourceDirectories) == 0 {
		return ToolSummary{
			SkipReason: "no source directories",
		}
	}
	runDirectories(ctx, config.SourceDirectories, func(directory string) {
		ignore, err := os.CreateTemp(directory, ".shopware-cli-prettier-ignore-*")
		if err != nil {
			execution.Fail(&ToolError{
				Err: fmt.Errorf("cannot create prettier ignore file: %w", err),
			})
			return
		}
		defer func() {
			if err := os.Remove(ignore.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
				execution.Fail(&ToolError{
					Err: fmt.Errorf("cannot remove prettier ignore file: %w", err),
				})
			}
		}()
		_, writeErr := ignore.WriteString(ignoredPaths)
		if err := errors.Join(writeErr, ignore.Close()); err != nil {
			execution.Fail(&ToolError{
				Err: fmt.Errorf("cannot write prettier ignore file: %w", err),
			})
			return
		}
		// Pass the ignore file relative to the working directory: Prettier matches patterns relative
		// to the ignore file's directory and resolves its cwd to the real path, so an
		// absolute path below a symlinked directory would never match.
		args := []string{
			path.Join(config.ToolDirectory, "js", "node_modules", ".bin", "prettier"),
			"--config", path.Join(config.ToolDirectory, "js", "configs", "prettierrc.js"),
			"--ignore-path", filepath.Base(ignore.Name()), "--ignore-path", ".gitignore", "--ignore-path", ".prettierignore", "--no-color", ".",
		}
		operation := OperationFormat
		if dryRun {
			operation = OperationCheck
			args = append(args, "--list-different")
		} else {
			args = append(args, "--write")
		}
		cmd := execution.Runner().Node().Command(args...).
			WithDir(directory)
		subprocess := execution.Run(ctx, operation, cmd)
		output, runErr := subprocess.Stdout, subprocess.Err
		if !p.isExpectedPrettierExit(runErr, dryRun) || strings.Contains(subprocess.Stderr, "[error]") || (runErr != nil && strings.TrimSpace(output) == "") {
			if runErr == nil {
				runErr = errors.New("prettier reported an error")
			}
			execution.Fail(subprocess.ToolError(fmt.Errorf("cannot run prettier in %s: %w", directory, runErr)))
			return
		}
		parsed, err := p.Parse(output)
		if err != nil {
			execution.Fail(subprocess.ToolError(fmt.Errorf("cannot parse prettier output: %w", err)))
			return
		}
		var changedFiles []string
		for _, file := range parsed.Files {
			if file.Unchanged {
				continue
			}
			filePath := file.Path
			if !filepath.IsAbs(filePath) {
				filePath = filepath.Join(directory, filePath)
			}
			if !dryRun {
				changedFiles = append(changedFiles, filePath)
				continue
			}
			execution.AddFindings(validation.CheckResult{
				Path:       validation.NormalizeSourcePath(filePath, config.RootDir),
				Message:    "Formatting violations found. Run format without dry-run to resolve them.",
				Severity:   validation.SeverityError,
				Identifier: "prettier/format",
			})
		}
		if len(changedFiles) > 0 {
			execution.AddChangedFiles(changedFiles...)
		}
	})
	if !dryRun {
		return ToolSummary{
			ChangeAction: ChangeActionFormatted,
		}
	}
	return ToolSummary{}
}

// isExpectedPrettierExit reports whether Prettier completed with an expected exit status.
// Exit code 1 is accepted only for dry runs. Stderr is checked separately for errors.
// All other exit codes and execution errors are treated as failures.
func (p Prettier) isExpectedPrettierExit(err error, dryRun bool) bool {
	return err == nil || (dryRun && expectedExit(err, 1))
}

// Parse converts Prettier output into structured results.
// Supports both --list-different and --write output formats.
func (p Prettier) Parse(output string) (PrettierOutput, error) {
	output = strings.TrimSpace(output)
	if output == "" {
		return PrettierOutput{}, nil
	}

	var files []PrettierOutputFile
	var parsingErrors []error

	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		file := PrettierOutputFile{}

		// --write marks files that did not require changes.
		if strings.HasSuffix(line, " (unchanged)") {
			file.Unchanged = true
			line = strings.TrimSuffix(line, " (unchanged)")
		}

		// --write includes processing time in milliseconds.
		if idx := strings.LastIndex(line, " "); idx >= 0 && strings.HasSuffix(line, "ms") {
			time, err := strconv.Atoi(strings.TrimSuffix(line[idx+1:], "ms"))
			if err != nil {
				parsingErrors = append(parsingErrors, fmt.Errorf(
					"failed to parse processing time for %q: %w",
					line,
					err))
				continue
			}

			file.Time = time
			line = line[:idx]
		}

		file.Path = line
		files = append(files, file)
	}

	if len(parsingErrors) > 0 {
		return PrettierOutput{}, errors.Join(parsingErrors...)
	}

	return PrettierOutput{
		Files: files,
	}, nil
}

func init() {
	AddTool(Prettier{})
}
