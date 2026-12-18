package verifier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/shopware/shopware-cli/internal/validation"
)

// PHP-CS-Fixer combines exit-code bitflags to report multiple conditions.
// Values are documented at https://cs.symfony.com/doc/usage.html#exit-code.
const (
	phpCsFixerExitInvalidSyntax = 4
	phpCsFixerExitNeedsFixing   = 8
)

type PhpCsFixerOutput struct {
	Files []struct {
		Name          string   `json:"name"`
		AppliedFixers []string `json:"appliedFixers,omitempty"`
	} `json:"files"`
}

type PHPCSFixer struct{}

func (p PHPCSFixer) Name() string {
	return "php-cs-fixer"
}

func (p PHPCSFixer) Check(ctx context.Context, config ToolConfig, execution *ToolExecution) ToolSummary {
	return p.Format(ctx, config, execution, true)
}

const phpCsFixerConfigFile = ".php-cs-fixer.dist.php"

func (p PHPCSFixer) getConfigPath(toolDirectory, rootDir string) string {
	if _, err := os.Stat(path.Join(rootDir, phpCsFixerConfigFile)); err == nil {
		return path.Join(rootDir, phpCsFixerConfigFile)
	}

	return path.Join(toolDirectory, "php", "configs", "php-cs-fixer.dist.php")
}

func (p PHPCSFixer) Format(ctx context.Context, config ToolConfig, execution *ToolExecution, dryRun bool) ToolSummary {
	if result, applicable := preparePHPTool(config, execution); !applicable {
		return result
	}
	configPath := p.getConfigPath(config.ToolDirectory, config.RootDir)
	// The default override path mode replaces a Finder that defines its directories,
	// dropping the extension's exclusions. Intersection mode keeps them but rejects a
	// Finder without directories, which override mode completes instead. Projects keep
	// override mode, so a root Finder does not decide which plugin files are checked.
	pathMode := "override"
	if !config.IsProject && configPath == path.Join(config.RootDir, phpCsFixerConfigFile) {
		pathMode = "intersection"
	}
	operation := OperationFormat
	if dryRun {
		operation = OperationCheck
	}
	runDirectories(ctx, config.SourceDirectories, func(directory string) {
		run := func(pathMode string) SubprocessResult {
			args := []string{
				"fix", "--show-progress", "dots", "-vv", "--no-ansi", "--format", "json",
				"--config", configPath, "--path-mode", pathMode, directory,
			}
			if dryRun {
				args = append(args, "--dry-run")
			}
			cmd := CommandContext(ctx, path.Join(config.ToolDirectory, "php", "vendor", "bin", "php-cs-fixer"), args...)
			cmd.Dir = config.RootDir
			return execution.Run(operation, cmd)
		}
		subprocess := run(pathMode)
		if pathMode == "intersection" && strings.Contains(subprocess.Stderr, "not-fully defined Finder") {
			subprocess = run("override")
		}
		output, stderr, runErr := []byte(subprocess.Stdout), []byte(subprocess.Stderr), subprocess.Err
		if !p.isExpectedPHPCSFixerExit(runErr) {
			execution.Fail(subprocess.ToolError(fmt.Errorf("cannot run php-cs-fixer in %s: %w", directory, runErr)))
			return
		}
		if diagnostics := phpCsFixerDiagnostics(string(stderr), runErr); diagnostics != "" {
			execution.AddFindings(validation.CheckResult{
				Path: directory, Message: diagnostics, Severity: validation.SeverityError, Identifier: "php-cs-fixer/error",
			})
		}
		var parsed PhpCsFixerOutput
		if err := json.Unmarshal(output, &parsed); err != nil {
			execution.Fail(subprocess.ToolError(fmt.Errorf("cannot parse php-cs-fixer output: %w", err)))
			return
		}
		if parsed.Files == nil {
			execution.Fail(subprocess.ToolError(errors.New("cannot parse php-cs-fixer output: missing file results")))
			return
		}
		var changedFiles []string
		for _, file := range parsed.Files {
			if !dryRun {
				filePath := file.Name
				if strings.TrimSpace(filePath) == "" {
					continue
				}
				if !filepath.IsAbs(filePath) {
					filePath = filepath.Join(config.RootDir, filePath)
				}
				changedFiles = append(changedFiles, filePath)
				continue
			}
			for _, fixer := range file.AppliedFixers {
				execution.AddFindings(validation.CheckResult{
					Path: validation.NormalizeSourcePath(file.Name, config.RootDir), Line: 1,
					Message:  "Formatting violations found. Run format without dry-run to resolve them.",
					Severity: validation.SeverityError, Identifier: "php-cs-fixer/" + fixer,
				})
			}
		}
		if len(changedFiles) > 0 {
			execution.AddChangedFiles(changedFiles...)
		}
	})
	if !dryRun {
		return ToolSummary{ChangeAction: ChangeActionFormatted}
	}
	return ToolSummary{}
}

// phpCsFixerDiagnostics extracts errors from stderr and falls back to the process
// error when the exit code reports invalid PHP without any diagnostic output.
func phpCsFixerDiagnostics(stderr string, err error) string {
	const errorHeading = "Files that were not fixed due to errors reported during "
	if index := strings.Index(stderr, errorHeading); index >= 0 {
		return strings.TrimSpace(stderr[index:])
	}

	var exitErr *exec.ExitError
	// PHP-CS-Fixer uses bit flags for exit codes. Test whether the invalid syntax flag is set.
	if errors.As(err, &exitErr) && exitErr.ExitCode()&phpCsFixerExitInvalidSyntax != 0 {
		return commandOutputOrError(stderr, nil, err)
	}

	return ""
}

// isExpectedPHPCSFixerExit reports whether PHP-CS-Fixer completed without a critical error.
// A nil error indicates a successful exit (code 0). Non-zero exit codes are accepted
// only if they contain known reporting flags for invalid syntax or files needing fixes.
func (p PHPCSFixer) isExpectedPHPCSFixerExit(err error) bool {
	if err == nil {
		return true
	}

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return false
	}

	// Combine the two accepted finding flags into one mask.
	const findings = phpCsFixerExitInvalidSyntax | phpCsFixerExitNeedsFixing

	// Apply bitwise AND to the exit code using the inverted mask of accepted flags.
	// The result is zero only when the exit code contains no flags outside the accepted mask.
	return exitErr.ExitCode() & ^findings == 0
}

func init() {
	AddTool(PHPCSFixer{})
}
