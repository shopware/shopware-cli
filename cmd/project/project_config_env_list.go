package project

import (
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/tui"
)

var projectConfigEnvListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List the environments of the project config",
	Long: `List every environment with its type, target and the result of its last test.

Pass --refresh to test every environment before listing it. The list command
reports failures in the status column. Use "env test" for a failing exit code.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		formatName, err := cmd.Flags().GetString("format")
		if err != nil {
			return err
		}
		format, err := tui.ParseTableFormat(formatName)
		if err != nil {
			return err
		}
		project, err := loadEnvProject(cmd)
		if err != nil {
			return err
		}

		if refresh, _ := cmd.Flags().GetBool("refresh"); refresh {
			if _, err := project.RunTests(cmd.Context(), project.Names(), executor.ProbeSSH, nil); err != nil {
				return err
			}
		}

		return writeEnvironmentList(cmd.OutOrStdout(), format, environment.Overviews(project.Config, project.Store, time.Now()))
	},
}

func writeEnvironmentList(w io.Writer, format tui.TableFormat, overviews []environment.Overview) error {
	table := tui.NewTable(
		tui.TableColumn{
			Title:   "Environment",
			JSONKey: "name",
		},
		tui.TableColumn{
			Title:   "Type",
			JSONKey: "type",
		},
		tui.TableColumn{
			Title:   "Status",
			JSONKey: "status",
		},
		tui.TableColumn{
			Title:   "Last test",
			JSONKey: "last_test",
		},
		tui.TableColumn{
			Title:   "Target",
			JSONKey: "target",
		},
	)
	for _, overview := range overviews {
		status := "not_ready"
		if overview.Ready {
			status = "ready"
		}
		target := strings.TrimPrefix(environment.Target(overview.Config), overview.Type+" · ")
		row := map[string]any{
			"name":      overview.Name,
			"type":      overview.Type,
			"status":    status,
			"limited":   overview.Limited,
			"last_test": overview.LastTest,
			"tested_at": nil,
			"target":    target,
		}
		if !overview.TestedAt.IsZero() {
			row["tested_at"] = overview.TestedAt
		}
		table.AddRowWithJSON(row, overview.Name, overview.Type, envStatusLabel(overview.Ready, overview.Limited), overview.LastTest, target)
	}
	return table.Write(w, format)
}
