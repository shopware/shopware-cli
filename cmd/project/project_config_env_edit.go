package project

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/environment"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/logging"
)

var projectConfigEnvEditCmd = &cobra.Command{
	Use:   "edit [name]",
	Short: "Change an environment of the project config",
	Long: `Change the settings of an environment and keep the rest of the project config
as it is.

Asks what to change when no setting is passed. An empty value removes the
setting, so the default applies again. The environment counts as untested
afterwards.`,
	Example: `  shopware-cli project config env edit production --host new.example.com --port 2222`,
	Args:    cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		project, err := loadEnvProject(cmd)
		if err != nil {
			return err
		}

		name := environmentName
		if len(args) == 1 {
			name = args[0]
		}
		change := envChangeFromFlags(cmd)

		if name == "" || change.Empty() {
			if !system.IsInteractionEnabled(cmd.Context()) {
				return errors.New("cannot edit environment without interaction: pass the name and the settings to change, e.g. --host")
			}
			wizard := newEnvWizard(cmd, project.Path)
			if name == "" {
				if name, err = wizard.pick("edit", ""); err != nil {
					return wizard.direct(err)
				}
			}
			if change.Empty() {
				return wizard.direct(wizard.edit(name, ""))
			}
		}

		env, err := project.Config.ResolveEnvironment(name)
		if err != nil {
			return err
		}
		if env.Type != executor.TypeSSH && change.ChangesSSH() {
			envType := env.Type
			if envType == "" {
				envType = executor.TypeLocal
			}
			return fmt.Errorf("cannot edit environment %s: SSH settings cannot be changed on a %s environment", name, envType)
		}
		if change.Host != nil && *change.Host != "" {
			if err := environment.ValidateHost(*change.Host); err != nil {
				return fmt.Errorf("cannot edit environment %s: --host: %w", name, err)
			}
		}
		if err := shop.UpdateEnvironment(project.Path, name, change); err != nil {
			return err
		}
		if change.Name != nil && *change.Name != name {
			if err := project.Store.Rename(name, *change.Name); err != nil {
				return err
			}
			name = *change.Name
		}
		logging.FromContext(cmd.Context()).Infof("Saved environment %s to %s", name, project.Path)
		return nil
	},
}

// envChangeFromFlags builds a change from the flags that were passed, so an
// explicitly empty value removes the setting.
func envChangeFromFlags(cmd *cobra.Command) shop.EnvironmentChange {
	var change shop.EnvironmentChange
	for flag, target := range map[string]**string{
		"name":          &change.Name,
		"url":           &change.URL,
		"host":          &change.Host,
		"directory":     &change.Directory,
		"user":          &change.User,
		"identity-file": &change.IdentityFile,
		"php-binary":    &change.PHPBinary,
	} {
		if cmd.Flags().Changed(flag) {
			value, _ := cmd.Flags().GetString(flag)
			*target = &value
		}
	}
	if cmd.Flags().Changed("port") {
		port, _ := cmd.Flags().GetInt("port")
		change.Port = &port
	}
	return change
}
