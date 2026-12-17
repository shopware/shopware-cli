package project

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tui"
)

var projectConfigEnvCmd = &cobra.Command{
	Use:   "env",
	Short: "Manage the environments of the project config",
	Long: `Open a guided menu to list, add, edit, test and remove the environments of the
project config.

Each action is also available as a subcommand for scripts. Test results are
remembered per machine and shown as READY or NOT READY.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if !system.IsInteractionEnabled(cmd.Context()) {
			return errors.New("cannot open the environments menu without interaction: use the list, add, edit, test or remove subcommand")
		}
		project, err := loadEnvProject(cmd)
		if err != nil {
			return err
		}
		return newEnvWizard(cmd, project.Path).menu()
	},
}

func init() {
	projectConfigCmd.AddCommand(projectConfigEnvCmd)
	projectConfigEnvCmd.AddCommand(projectConfigEnvListCmd, projectConfigEnvAddCmd, projectConfigEnvEditCmd, projectConfigEnvTestCmd, projectConfigEnvRemoveCmd)

	projectConfigEnvListCmd.Flags().Bool("refresh", false, "Test all environments before listing their status")
	projectConfigEnvListCmd.Flags().String("format", string(tui.TableFormatTable), "Output format (table, json)")

	for _, cmd := range []*cobra.Command{projectConfigEnvAddCmd, projectConfigEnvEditCmd} {
		cmd.Flags().String("url", "", "Shop URL of the environment")
		cmd.Flags().String("host", "", "SSH host name or IP address")
		cmd.Flags().String("directory", "", "Absolute path of the Shopware project on the remote host")
		cmd.Flags().String("user", "", "SSH user")
		cmd.Flags().Int("port", 0, "SSH port")
		cmd.Flags().String("identity-file", "", "Path to the SSH private key file")
		cmd.Flags().String("php-binary", "", "PHP binary on the remote host")
	}
	projectConfigEnvAddCmd.Flags().Bool("test", false, "Test the environment after adding it")
	projectConfigEnvEditCmd.Flags().String("name", "", "New name of the environment")
	projectConfigEnvTestCmd.Flags().Bool("all", false, "Test every environment of the project config")
	projectConfigEnvRemoveCmd.Flags().Bool("force", false, "Remove without confirmation")

	for _, cmd := range []*cobra.Command{projectConfigEnvEditCmd, projectConfigEnvTestCmd, projectConfigEnvRemoveCmd} {
		cmd.ValidArgsFunction = completeEnvironmentNames
	}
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
