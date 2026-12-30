package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/logging"
)

var projectConfigEnvTestCmd = &cobra.Command{
	Use:   "test [name...]",
	Short: "Test the connection, configuration and capabilities of environments",
	Long: `Connect to each environment and check that its directory is a Shopware project
and which commands work against it.

SSH connections are opened without prompts, so authentication has to work
through a key file or the ssh agent. The command fails when an environment is
NOT READY.`,
	Example: `  shopware-cli project config env test production staging
  shopware-cli project config env test --all`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		project, err := loadEnvProject(cmd)
		if err != nil {
			return err
		}

		names := args
		if all, _ := cmd.Flags().GetBool("all"); all {
			if len(args) > 0 {
				return errors.New("cannot test environments: pass names or --all, not both")
			}
			names = project.Names()
		} else if len(names) == 0 && environmentName != "" {
			names = []string{environmentName}
		}

		if len(names) == 0 {
			if !system.IsInteractionEnabled(cmd.Context()) {
				return errors.New("cannot test environments without interaction: pass environment names or --all")
			}
			wizard := newEnvWizard(cmd, project.Path)
			return wizard.direct(wizard.test(""))
		}

		return testEnvironments(cmd, project.Path, names)
	},
}

// errEnvNotReady exits non-zero after the failed checks were printed.
var errEnvNotReady = logging.NewSilent("environment is not ready")

// testEnvironments tests the named environments, prints each result and
// remembers it. It fails when an environment is not ready.
func testEnvironments(cmd *cobra.Command, configPath string, names []string) error {
	results, err := runEnvironmentTests(cmd, configPath, names)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(results, func(result environment.Result) bool { return !result.Ready }) {
		return errEnvNotReady
	}
	return nil
}

func runEnvironmentTests(cmd *cobra.Command, configPath string, names []string) ([]environment.Result, error) {
	project, err := environment.ReadProject(cmd.Context(), configPath)
	if err != nil {
		return nil, err
	}

	probe := func(ctx context.Context, cfg *shop.EnvironmentSSHConfig) executor.SSHProbe {
		var result executor.SSHProbe
		err := runStep(ctx, fmt.Sprintf("Testing %s...", cfg.Host), func(ctx context.Context) error {
			result = executor.ProbeSSH(ctx, cfg)
			return ctx.Err()
		})
		if err != nil {
			return executor.SSHProbe{
				Error: err.Error(),
			}
		}
		return result
	}
	return project.RunTests(cmd.Context(), names, probe, func(result environment.Result) { writeEnvResult(cmd.OutOrStdout(), result) })
}

func writeEnvResult(w io.Writer, result environment.Result) {
	headline := tui.CheckOK()
	switch {
	case !result.Ready:
		headline = tui.CheckFail()
	case result.Limited:
		headline = tui.CheckWarn()
	}
	_, _ = fmt.Fprintf(w, "%s %s is %s\n", headline, tui.BoldText.Render(result.Name), envStatusLabel(result.Ready, result.Limited))
	_, _ = fmt.Fprintf(w, "  %s\n", tui.DimText.Render(result.Target))

	for _, check := range result.Checks {
		glyph, summary := tui.DimText.Render("○"), tui.DimText.Render(check.Summary)
		switch check.State {
		case environment.CheckOK:
			glyph, summary = tui.CheckOK(), check.Summary
		case environment.CheckWarn:
			glyph, summary = tui.YellowText.Render("!"), check.Summary
		case environment.CheckFail:
			glyph, summary = tui.CheckFail(), check.Summary
		case environment.CheckSkipped:
		}
		_, _ = fmt.Fprintf(w, "  %s %-14s %s\n", glyph, check.Name, summary)
		if check.Detail != "" {
			_, _ = fmt.Fprintf(w, "    %-14s %s\n", "", tui.DimText.Render(check.Detail))
		}
	}

	if result.Hint != "" {
		_, _ = fmt.Fprintf(w, "\n  %s\n", result.Hint)
	}
	_, _ = fmt.Fprintln(w)
}
