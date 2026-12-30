package system

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/logging"
)

type MissingDependency struct {
	Name   string
	Reason string
	// ID is the stable telemetry identifier, such as docker_not_running.
	ID string
}

// ErrMissingDependencies matches every MissingDependenciesError with errors.Is.
var ErrMissingDependencies = logging.NewSilent("missing required dependencies")

// MissingDependenciesError stops a command whose missing dependencies were already explained.
type MissingDependenciesError struct {
	Missing []MissingDependency
}

func (e *MissingDependenciesError) Error() string {
	return ErrMissingDependencies.Error()
}

// SilenceError prevents logging the dependency explanation a second time.
func (e *MissingDependenciesError) SilenceError() {}

// Is lets errors.Is match the error against ErrMissingDependencies.
func (e *MissingDependenciesError) Is(target error) bool {
	return target == ErrMissingDependencies
}

// IDs returns the sorted, de-duplicated identifiers of the missing dependencies.
func (e *MissingDependenciesError) IDs() []string {
	ids := make([]string, 0, len(e.Missing))
	for _, m := range e.Missing {
		ids = append(ids, cmp.Or(m.ID, "other"))
	}
	slices.Sort(ids)

	return slices.Compact(ids)
}

const dockerComposePlugin = "Docker Compose plugin"

// dockerProbeTimeout bounds one docker CLI probe. A stopped daemon fails
// immediately; this only caps a daemon that accepts the connection and does
// not answer, such as dockerd or Docker Desktop still starting. Each probe
// gets its own timeout. One shared deadline used to expire during a slow
// daemon check, which was reported as Docker not running, and then fail the
// Compose check on that expired context, so the plugin looked missing too.
// Tests shorten it to cover a hung probe without waiting.
var dockerProbeTimeout = 30 * time.Second

type Incompatibility struct {
	Title       string
	Description string
}

// CheckIncompatibilities returns soft-warning issues with the chosen setup
// (e.g. macOS Docker without libkrun, or a project folder on a Windows-mounted
// path under WSL) that don't block project creation but degrade performance.
func CheckIncompatibilities(useDocker bool, projectFolder string) []Incompatibility {
	var incompatibilities []Incompatibility

	if useDocker && runtime.GOOS == "darwin" && !IsDockerUsingLibkrun() {
		incompatibilities = append(incompatibilities, Incompatibility{
			Title:       "Using Docker on macOS without libkrun (Docker VMM) may cause severe performance issues with file watching",
			Description: "Consider enabling libkrun in Docker Desktop settings for improved host mount performance",
		})
	}

	if IsWSL() && IsWSLWindowsMount(projectFolder) {
		incompatibilities = append(incompatibilities, Incompatibility{
			Title:       "Creating a project in a Windows-mounted directory (/mnt/c, etc.) under WSL is known to cause severe performance issues",
			Description: "Consider creating the project in the native Linux filesystem instead (e.g., ~/projects/)",
		})
	}

	return incompatibilities
}

// PHPVersionChecker is satisfied by anything that can verify a PHP version
// string against a constraint (e.g. shop.PHPConstraint). The interface
// keeps the system package free of cyclic imports.
type PHPVersionChecker interface {
	Check(phpVersion string) bool
	String() string
}

// CheckProjectDependencies returns the dependencies required to set up a
// Shopware project that are not currently available. When useDocker is true
// and we are not already inside a container, only Docker and its Compose plugin are required;
// otherwise PHP 8.2+ must be present locally (Composer is not required — a
// PHAR copy is downloaded on demand when it is missing, see ResolveComposer).
// If phpConstraint is non-nil and the checked PHP does not satisfy it, that
// mismatch is reported as well. phpBinary selects the PHP executable to
// check; when empty, the ambient PHP (PHP_BINARY or PATH) is checked instead.
func CheckProjectDependencies(ctx context.Context, useDocker bool, phpConstraint PHPVersionChecker, phpBinary string) []MissingDependency {
	var missing []MissingDependency

	if useDocker && !IsInsideContainer() {
		if _, err := exec.LookPath("docker"); err != nil {
			return append(missing, MissingDependency{
				Name:   "Docker",
				Reason: "not installed",
				ID:     "docker_not_installed",
			})
		}
		if err := runDockerProbe(ctx, "version"); err != nil {
			missing = append(missing, MissingDependency{
				Name:   "Docker",
				Reason: "not running",
				ID:     "docker_not_running",
			})
		}
		if err := runDockerProbe(ctx, "compose", "version"); err != nil {
			missing = append(missing, MissingDependency{
				Name:   dockerComposePlugin,
				Reason: "not installed",
				ID:     "compose_plugin_missing",
			})
		}
		return missing
	}

	installed, err := installedPHPVersion(ctx, phpBinary)
	phpOk := err == nil && phpVersionAtLeast(installed, "8.2")
	switch {
	case err != nil:
		missing = append(missing, MissingDependency{
			Name:   "PHP 8.2+",
			Reason: "not installed",
			ID:     "php_not_installed",
		})
	case !phpOk:
		missing = append(missing, MissingDependency{
			Name:   "PHP 8.2+",
			Reason: "found PHP " + strings.TrimSpace(installed),
			ID:     "php_version",
		})
	default:
		if phpConstraint != nil && !phpConstraint.Check(installed) {
			missing = append(missing, MissingDependency{
				Name:   fmt.Sprintf("PHP %s", phpConstraint),
				Reason: "found PHP " + strings.TrimSpace(installed),
				ID:     "php_version",
			})
		}
	}

	return missing
}

// runDockerProbe runs one docker CLI invocation with its own timeout, so a
// slow daemon probe cannot cancel the Compose plugin probe that follows.
func runDockerProbe(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, dockerProbeTimeout)
	defer cancel()

	return exec.CommandContext(ctx, "docker", args...).Run()
}

// installedPHPVersion returns the version of the given PHP binary, or of the
// ambient PHP (PHP_BINARY or PATH) when phpBinary is empty.
func installedPHPVersion(ctx context.Context, phpBinary string) (string, error) {
	if phpBinary != "" {
		return GetPHPVersionOfBinary(ctx, phpBinary)
	}
	return GetInstalledPHPVersion(ctx)
}

// ValidateProjectDependencies runs CheckProjectDependencies and, when
// something is missing, prints the rendered explanation to stderr and returns
// an error. action and dockerHint are passed through to
// RenderMissingDependencies to phrase the help text for the calling command.
// phpBinary optionally selects the PHP executable to check instead of the
// ambient one.
func ValidateProjectDependencies(ctx context.Context, useDocker bool, phpConstraint PHPVersionChecker, action, dockerHint, phpBinary string) error {
	missing := CheckProjectDependencies(ctx, useDocker, phpConstraint, phpBinary)
	if len(missing) == 0 {
		return nil
	}

	fmt.Fprintln(os.Stderr, RenderMissingDependencies(useDocker, missing, action, dockerHint))
	return &MissingDependenciesError{
		Missing: missing,
	}
}

// phpDependencyConstraint returns the constraint text from a PHP-related
// missing dependency (e.g. "8.2+" or "~8.2.0 || ~8.3.0") and whether one was
// found.
func phpDependencyConstraint(missing []MissingDependency) (string, bool) {
	for _, m := range missing {
		if after, ok := strings.CutPrefix(m.Name, "PHP "); ok {
			return after, true
		}
	}
	return "", false
}

// phpBinaryExample returns an illustrative PHP_BINARY value for the given
// constraint (e.g. "PHP_BINARY=/usr/bin/php8.3").
func phpBinaryExample(constraint string) string {
	for _, v := range []string{"8.5", "8.4", "8.3", "8.2"} {
		if strings.Contains(constraint, v) {
			return "PHP_BINARY=/usr/bin/php" + v
		}
	}
	return "PHP_BINARY=/usr/bin/php8.2"
}

// onlyDockerDependencies reports whether every missing dependency is Docker or its Compose plugin.
func onlyDockerDependencies(missing []MissingDependency) bool {
	return len(missing) > 0 && !slices.ContainsFunc(missing, func(m MissingDependency) bool {
		return m.Name != "Docker" && m.Name != dockerComposePlugin
	})
}

// DockerSteps lists what to do about the missing Docker dependencies, e.g. "start Docker and install the Docker Compose plugin".
func DockerSteps(missing []MissingDependency) string {
	var steps []string
	for _, m := range missing {
		switch {
		case m.Name == dockerComposePlugin:
			steps = append(steps, "install the Docker Compose plugin")
		case m.Reason == "not running":
			steps = append(steps, "start Docker")
		default:
			steps = append(steps, "install Docker")
		}
	}

	return strings.Join(steps, " and ")
}

// dockerInstruction phrases the Docker steps, e.g. "Start Docker and try again."
func dockerInstruction(missing []MissingDependency) string {
	sentence := DockerSteps(missing)
	sentence = strings.ToUpper(sentence[:1]) + sentence[1:]
	if len(missing) == 1 {
		return sentence + " and try again."
	}

	return sentence + ", then try again."
}

func RenderMissingDependencies(useDocker bool, missing []MissingDependency, action, dockerHint string) string {
	var b strings.Builder

	b.WriteString(tui.RedText.Bold(true).Render("Missing Dependencies"))
	b.WriteString("\n\n")
	b.WriteString("The following requirement")
	if len(missing) == 1 {
		b.WriteString(" is")
	} else {
		b.WriteString("s are")
	}
	b.WriteString(" not met:\n\n")

	cross := tui.RedText.Render("✗")
	for _, m := range missing {
		fmt.Fprintf(&b, "  %s %s %s\n", cross, tui.BoldText.Render(m.Name), tui.DimText.Render("("+m.Reason+")"))
	}

	b.WriteString("\n")
	arrow := tui.GreenText.Render("→")
	insideContainer := IsInsideContainer()

	switch {
	case useDocker && onlyDockerDependencies(missing):
		b.WriteString(tui.BoldText.Render(dockerInstruction(missing)))
	case insideContainer:
		b.WriteString(tui.BoldText.Render(fmt.Sprintf("To %s from inside this container, install:", action)))
		b.WriteString("\n\n")
		b.WriteString("  ")
		b.WriteString(arrow)
		b.WriteString(" ")
		b.WriteString(tui.BoldText.Render("PHP 8.2+"))
		b.WriteString("\n")
		b.WriteString("    PHP: ")
		b.WriteString(tui.BlueText.Render("https://www.php.net/downloads.php"))
		b.WriteString("\n")
	default:
		phpConstraint, hasPHP := phpDependencyConstraint(missing)

		b.WriteString(tui.BoldText.Render(fmt.Sprintf("To %s, either:", action)))
		b.WriteString("\n\n")
		b.WriteString("  ")
		b.WriteString(arrow)
		b.WriteString(" ")
		b.WriteString(tui.RecommendedText.Render("Docker"))
		b.WriteString(" ")
		b.WriteString(tui.DimText.Render("(recommended)"))
		b.WriteString(": ")
		if !useDocker && dockerHint != "" {
			b.WriteString(dockerHint)
		} else {
			b.WriteString(tui.DimText.Render("re-run with " + tui.BoldText.Render("--docker")))
		}
		b.WriteString("\n")
		b.WriteString("    ")
		b.WriteString(tui.BlueText.Render("https://docs.docker.com/get-docker/"))
		b.WriteString("\n")
		b.WriteString("\n")

		if hasPHP {
			phpText := fmt.Sprintf("Install a PHP version matching %s, or point PHP_BINARY at one", phpConstraint)
			b.WriteString("  ")
			b.WriteString(arrow)
			b.WriteString(" ")
			b.WriteString(tui.BoldText.Render(phpText))
			b.WriteString("\n")
			b.WriteString("    ")
			b.WriteString(tui.DimText.Render("(e.g. " + phpBinaryExample(phpConstraint) + ")"))
			b.WriteString("\n")
			b.WriteString("    PHP: ")
			b.WriteString(tui.BlueText.Render("https://www.php.net/downloads.php"))
			b.WriteString("\n")
		} else {
			b.WriteString("  ")
			b.WriteString(arrow)
			b.WriteString(" ")
			b.WriteString(tui.BoldText.Render("PHP 8.2+"))
			b.WriteString("\n")
			b.WriteString("    PHP: ")
			b.WriteString(tui.BlueText.Render("https://www.php.net/downloads.php"))
			b.WriteString("\n")
		}
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(tui.BlueColor).
		Padding(1, 2).
		Render(strings.TrimRight(b.String(), "\n"))
}
