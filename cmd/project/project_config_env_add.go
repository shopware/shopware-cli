package project

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/logging"
)

var projectConfigEnvAddCmd = &cobra.Command{
	Use:   "add [name]",
	Short: "Add an SSH environment to the project config",
	Long: `Add an environment that points at a Shopware project on a remote host.

Pass the name, --host and --directory to add the environment.`,
	Example: `  shopware-cli project config env add preprod --url https://preprod.example.com --host preprod.example.com --directory /var/www/shop/current`,
	Args:    cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		project, err := loadEnvProject(cmd)
		if err != nil {
			return err
		}

		var input environment.Settings
		if len(args) == 1 {
			input.Name = args[0]
		}
		input.URL, _ = cmd.Flags().GetString("url")
		input.Host, _ = cmd.Flags().GetString("host")
		input.Directory, _ = cmd.Flags().GetString("directory")
		input.User, _ = cmd.Flags().GetString("user")
		input.Port, _ = cmd.Flags().GetInt("port")
		input.IdentityFile, _ = cmd.Flags().GetString("identity-file")
		input.PHPBinary, _ = cmd.Flags().GetString("php-binary")
		test, _ := cmd.Flags().GetBool("test")

		if input.Name == "" || input.Host == "" || input.Directory == "" {
			return errors.New("cannot add environment: pass the name, --host and --directory")
		}

		if err := environment.ValidateHost(input.Host); err != nil {
			return fmt.Errorf("cannot add environment %s: --host: %w", input.Name, err)
		}
		if err := shop.AddEnvironment(project.Path, input.Name, input.Config()); err != nil {
			return err
		}
		logging.FromContext(cmd.Context()).Infof("Added environment %s to %s", input.Name, project.Path)

		if !test {
			return nil
		}
		return testEnvironments(cmd, project.Path, []string{input.Name})
	},
}
