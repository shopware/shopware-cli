package cmd

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/cliversion"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
)

var releaseNumber = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:\.[0-9]+)?(?:-?RC[0-9]+)?$`)

func reportVersion(value string) string {
	if !releaseNumber.MatchString(value) {
		return "unknown"
	}
	return value
}

func bugReport(cmd *cobra.Command, args []string) error {
	target, _, err := cmd.Root().Find(args)
	if err != nil || target == cmd.Root() || target == cmd || !target.Runnable() {
		return errors.New("specify the command to report, for example extension package")
	}
	sw := ""
	if root, findErr := shop.FindClosestShopwareProject(false); findErr == nil {
		sw = tracking.ReportableShopwareVersion(shop.DetectShopwareVersion(root))
	}
	if sw == "" {
		sw = "unknown"
	}
	cli := cliversion.Version
	if cli != "dev" {
		cli = reportVersion(cli)
	}
	php, _ := system.GetInstalledPHPVersion(cmd.Context())
	// Only print the canonical command path. Even positional arguments can
	// contain project names, local paths or credentials.
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Shopware Version: %s\nShopware CLI Version: %s\nPHP Version: %s\nOperating System: %s/%s\nCLI Command: %s\n",
		sw, cli, reportVersion(php), runtime.GOOS, runtime.GOARCH, target.CommandPath())
	return err
}

func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:     "bug-report command [args...]",
		Short:   "Print environment details for a bug report",
		Long:    "Print versions and the command name for the GitHub bug template. The command is never run. Arguments and flags are omitted. Use -- before the command to include flags in the input.",
		Example: "  shopware-cli bug-report extension package",
		Args:    cobra.MinimumNArgs(1),
		RunE:    bugReport,
	})
}
