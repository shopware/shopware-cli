package extension

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/cliversion"
	"github.com/shopware/shopware-cli/internal/extension"
)

var extensionSbomCmd = &cobra.Command{
	Use:   "sbom path",
	Short: "Generate a CycloneDX SBOM for an extension",
	Long: `Generate a Software Bill of Materials (SBOM) in the CycloneDX JSON format for
a single plugin or bundle. Apps are not supported, because most of an app runs
on its app server and is not part of the ZIP.

The extension itself is the root component. Its Composer requirements, such
as shopware/core or any other package, are installed by the shop and are not
shipped with the extension. They are listed as external components (CycloneDX
isExternal) with the required version range instead of a resolved version.
Their own dependencies are not listed.

Bundled components are what is physically present in the extension folder:
production npm packages from the package-lock.json files of the
Administration and Storefront sources, including extra bundles, and Composer
packages from vendor/composer/installed.json. A vendor folder only exists if
the extension ships its Composer dependencies, or if composer install was run
in the working copy. A working copy can therefore list many more packages
than the packaged extension.

The working copy is read as it is. To describe exactly what is shipped, use
extension package, which adds the SBOM of the packaged files to the ZIP.`,
	Example: `  # Write sbom.cdx.json into the extension folder
  shopware-cli extension sbom ./custom/plugins/MyPlugin

  # Explicit output file
  shopware-cli extension sbom ./custom/plugins/MyPlugin --output dist/MyPlugin.cdx.json`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		extPath, err := filepath.Abs(args[0])
		if err != nil {
			return err
		}

		ext, err := extension.GetExtensionByFolder(cmd.Context(), extPath)
		if err != nil {
			return fmt.Errorf("cannot detect extension type: %w", err)
		}

		output, err := cmd.Flags().GetString("output")
		if err != nil {
			return err
		}

		if output == "" {
			output = filepath.Join(extPath, extension.DefaultExtensionSBOMOutput)
		} else if output, err = filepath.Abs(output); err != nil {
			return err
		}

		if err := extension.WriteSBOM(cmd.Context(), ext, extPath, extension.SBOMOptions{
			ToolVersion: cliversion.Version,
		}, output); err != nil {
			return fmt.Errorf("cannot generate SBOM: %w", err)
		}

		return nil
	},
}

func init() {
	extensionRootCmd.AddCommand(extensionSbomCmd)
	extensionSbomCmd.Flags().StringP("output", "o", "", fmt.Sprintf("Output file path (default: %s in the extension folder)", extension.DefaultExtensionSBOMOutput))
}
