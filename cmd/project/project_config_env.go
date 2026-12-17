package project

import (
	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/tui"
)

var projectConfigEnvCmd = &cobra.Command{
	Use:   "env",
	Short: "Manage the environments of the project config",
}

func init() {
	projectConfigCmd.AddCommand(projectConfigEnvCmd)
	projectConfigEnvCmd.AddCommand(projectConfigEnvListCmd, projectConfigEnvTestCmd)

	projectConfigEnvListCmd.Flags().Bool("refresh", false, "Test all environments before listing their status")
	projectConfigEnvListCmd.Flags().String("format", string(tui.TableFormatTable), "Output format (table, json)")
	projectConfigEnvTestCmd.Flags().Bool("all", false, "Test every environment of the project config")
	projectConfigEnvTestCmd.ValidArgsFunction = completeEnvironmentNames
}

func loadEnvProject(cmd *cobra.Command) (*environment.Project, error) {
	projectRoot, err := shop.FindClosestShopwareProject(true)
	if err != nil {
		return nil, err
	}
	return environment.ReadProject(cmd.Context(), shop.SearchConfigPath(cmd.Context(), projectRoot, projectConfigPath))
}

func envStatusLabel(ready, limited bool) string {
	switch {
	case !ready:
		return tui.YellowText.Render("NOT READY")
	case limited:
		return tui.GreenText.Render("READY") + ", limited"
	default:
		return tui.GreenText.Render("READY")
	}
}
