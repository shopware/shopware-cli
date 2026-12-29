//go:build deployment

package project

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"

	"github.com/shopware/shopware-cli/internal/deployment"
	"github.com/shopware/shopware-cli/internal/tui"
)

// writeDeploymentPreflight renders a backend's preflight preview before
// confirmation or activation. Backends without PreflightProvider are a no-op.
func writeDeploymentPreflight(ctx context.Context, backend deployment.Backend, options deployment.PreflightOptions, output io.Writer) error {
	preview, ok, err := deployment.ResolvePreflight(ctx, backend, options)
	if err != nil || !ok {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("cannot resolve working directory: %w", err)
	}
	environment := options.Environment
	if environment == "" {
		environment = "local"
	}

	var summary strings.Builder
	summary.WriteString(tui.SectionTitleStyle.Render("Deployment preflight") + "\n")
	writeField := func(label, value string, emphasis deployment.PreflightEmphasis) {
		// Keep paths and configuration values on one line in terminal output.
		if strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) {
			value = strconv.Quote(value)
		}
		valueStyle := lipgloss.NewStyle()
		switch emphasis {
		case deployment.PreflightEmphasisNone:
		case deployment.PreflightEmphasisTitle:
			valueStyle = tui.SectionTitleStyle
		case deployment.PreflightEmphasisBold:
			valueStyle = tui.BoldStyle
		}
		fmt.Fprintf(&summary, "  %s %s\n", tui.DimStyle.Render(label+":"), valueStyle.Render(value))
	}
	writeField("Action", string(options.Action), deployment.PreflightEmphasisNone)
	writeField("Working directory", cwd, deployment.PreflightEmphasisNone)
	writeField("Project directory", preview.ProjectDirectory, deployment.PreflightEmphasisNone)
	if preview.ConfigPath != "" {
		writeField("Project config", preview.ConfigPath, deployment.PreflightEmphasisNone)
	}
	writeField("Environment", environment, deployment.PreflightEmphasisTitle)
	writeField("Deployment", options.Deployment.Reference, deployment.PreflightEmphasisTitle)
	if preview.ArchivePath != "" {
		writeField("Archive", preview.ArchivePath, deployment.PreflightEmphasisNone)
	}
	for _, target := range preview.Targets {
		summary.WriteByte('\n')
		for _, detail := range target.Fields {
			writeField(detail.Label, detail.Value, detail.Emphasis)
		}
	}
	summary.WriteByte('\n')
	if _, err := lipgloss.Fprint(output, summary.String()); err != nil {
		return fmt.Errorf("cannot display deployment preflight: %w", err)
	}
	return nil
}
