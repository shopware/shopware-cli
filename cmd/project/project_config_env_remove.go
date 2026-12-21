package project

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/logging"
)

var projectConfigEnvRemoveCmd = &cobra.Command{
	Use:     "remove [name...]",
	Aliases: []string{"rm"},
	Short:   "Remove environments from the project config",
	Long: `Remove environments from the project config.

The remote shop and its files are not touched.`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		project, err := loadEnvProject(cmd)
		if err != nil {
			return err
		}

		names := args
		if len(names) == 0 && environmentName != "" {
			names = []string{environmentName}
		}
		force, _ := cmd.Flags().GetBool("force")

		if !force {
			return errors.New("cannot remove environments: pass environment names and --force")
		}

		if len(names) == 0 {
			return errors.New("cannot remove environments: pass the names to remove")
		}
		for _, name := range names {
			if err := removeEnvironment(project, name); err != nil {
				return err
			}
			logging.FromContext(cmd.Context()).Infof("Removed environment %s from %s", name, project.Path)
		}
		return nil
	},
}

func removeEnvironment(project *environment.Project, name string) error {
	if err := shop.RemoveEnvironment(project.Path, name); err != nil {
		return err
	}
	return project.Store.Forget(name)
}
