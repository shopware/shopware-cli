//go:build deployment

package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	deploymentbackend "github.com/shopware/shopware-cli/internal/deployment/backend"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tui"
)

var projectDeploymentCmd = &cobra.Command{
	Use:     "deploy",
	Aliases: []string{"deployment"},
	Short:   "Manage project deployments",
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if environmentName != "" {
			return nil
		}
		// Only these commands accept a project directory; other positional
		// arguments identify deployments, not paths.
		var projectArgs []string
		switch cmd {
		case projectDeploymentInitCmd, projectDeploymentCreateCmd, projectDeploymentPackageArchiveCmd, projectDeploymentPackageContainerCmd:
			projectArgs = args
		}
		root, err := resolveDeploymentProjectRoot(projectArgs)
		if err != nil {
			return err
		}
		name, err := selectDeploymentEnvironment(cmd.Context(), root, projectConfigPath, cmd.InOrStdin(), cmd.ErrOrStderr())
		if err != nil {
			return err
		}
		return cmd.Flags().Set("env", name)
	},
}

func init() {
	projectRootCmd.AddCommand(projectDeploymentCmd)
}

func selectDeploymentEnvironment(ctx context.Context, root, configPath string, input io.Reader, output io.Writer) (string, error) {
	if !system.IsInteractionEnabled(ctx) {
		return "", errors.New("cannot select deployment environment without interaction: pass --env")
	}
	names, err := deploymentbackend.AvailableEnvironments(ctx, root, configPath)
	if err != nil {
		return "", err
	}
	return pickDeploymentEnvironment(ctx, names, func(choices []string) (string, error) {
		selected := choices[0]
		options := make([]huh.Option[string], 0, len(choices))
		for _, name := range choices {
			options = append(options, huh.NewOption(name, name))
		}
		err := huh.NewForm(huh.NewGroup(
			huh.NewSelect[string]().Title("Choose a deployment environment").Options(options...).Value(&selected),
		)).WithTheme(tui.ShopwareTheme()).WithInput(input).WithOutput(output).RunWithContext(ctx)
		return selected, err
	})
}

func pickDeploymentEnvironment(ctx context.Context, names []string, pick func([]string) (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	selected, err := pick(names)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("cannot select deployment environment: %w", err)
	}
	return selected, nil
}

func resolveDeploymentProjectRoot(args []string) (string, error) {
	var root string
	var err error
	if len(args) == 1 {
		root, err = filepath.Abs(args[0])
	} else {
		root, err = shop.FindClosestShopwareProject(false)
	}
	if err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("cannot read project directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("cannot use project path %q: it is not a directory", root)
	}
	return root, nil
}
