package extension

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	cp "github.com/otiai10/copy"
	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/archiver"
	"github.com/shopware/shopware-cli/internal/cliversion"
	"github.com/shopware/shopware-cli/internal/deprecation"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/validation"
	"github.com/shopware/shopware-cli/logging"
)

var (
	disableGit           = false
	extensionReleaseMode = false
)

var extensionPackageCmd = &cobra.Command{
	Use:   "package path [branch]",
	Short: "Build a distributable extension ZIP",
	Long:  "Build a ZIP of an extension. By default, files come from a clean Git checkout of the current tag or branch, so uncommitted changes are not included; use --disable-git to package the working copy. A folder outside a Git repository is packaged from the working copy. The build runs in a temporary folder and leaves the extension folder unchanged. The ZIP is named <name>-<tag-or-branch>.zip when a tag or branch is available, or <name>.zip otherwise, unless --filename is set. A CycloneDX SBOM of the packaged files is added to the extension as sbom.cdx.json; use --no-sbom to leave it out.",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		extPath, err := filepath.Abs(args[0])
		if err != nil {
			return err
		}

		var branch string
		if len(args) == 2 {
			branch = args[1]
		}

		ext, err := extension.GetExtensionByFolder(cmd.Context(), extPath)
		if err != nil {
			return fmt.Errorf("detect extension type: %w", err)
		}

		extCfg := ext.GetExtensionConfig()

		name, err := ext.GetName()
		if err != nil {
			return fmt.Errorf("get name: %w", err)
		}

		// Create temp dir
		tempDir, err := os.MkdirTemp("", "extension")
		if err != nil {
			return fmt.Errorf("create temp directory: %w", err)
		}

		extName, err := ext.GetName()
		if err != nil {
			return fmt.Errorf("get extension name: %w", err)
		}

		extDir := fmt.Sprintf("%s/%s/", tempDir, extName)

		err = os.Mkdir(extDir, 0o755)
		if err != nil {
			return fmt.Errorf("create temp directory: %w", err)
		}

		tempDir += "/"

		defer func(path string) {
			_ = os.RemoveAll(path)
		}(tempDir)

		var tag string

		// Extract files using strategy
		copyWorkingCopy := disableGit
		if !disableGit {
			gitCommit, _ := cmd.Flags().GetString("git-commit")

			tag, err = extension.GitCopyFolder(cmd.Context(), extPath, extDir, gitCommit)
			// Without Git there is no tag or branch to check out. Fall back to the working copy,
			// unless a flag asks for something only Git can provide.
			if errors.Is(err, extension.ErrNotGitRepository) && gitCommit == "" && !cmd.Flags().Changed("use-git-tag-as-version") {
				logging.FromContext(cmd.Context()).Warnf("Not inside a Git repository, packaging the working copy: %s", extPath)
				copyWorkingCopy = true
			} else if err != nil {
				return fmt.Errorf("copy via git: %w", err)
			} else {
				logging.FromContext(cmd.Context()).Infof("Checking out %s using Git", tag)
			}
		}

		if copyWorkingCopy {
			err = cp.Copy(extPath, extDir, copyOptions())
			if err != nil {
				return fmt.Errorf("copy files: %w", err)
			}
		}

		// User input wins
		if len(branch) > 0 {
			tag = branch
		}

		if extCfg.Build.Zip.Composer.Enabled {
			if err := executeHooks(cmd.Context(), ext, extCfg.Build.Zip.Composer.BeforeHooks, extDir); err != nil {
				return fmt.Errorf("before hooks composer: %w", err)
			}

			if err := extension.PrepareFolderForZipping(cmd.Context(), extDir, ext, extCfg); err != nil {
				return fmt.Errorf("prepare package: %w", err)
			}

			if err := executeHooks(cmd.Context(), ext, extCfg.Build.Zip.Composer.AfterHooks, extDir); err != nil {
				return fmt.Errorf("after hooks composer: %w", err)
			}
		}
		var tempExt extension.Extension
		if tempExt, err = extension.GetExtensionByFolder(cmd.Context(), extDir); err != nil {
			return err
		}

		if extCfg.Build.Zip.Assets.Enabled {
			if err := executeHooks(cmd.Context(), ext, extCfg.Build.Zip.Assets.BeforeHooks, extDir); err != nil {
				return fmt.Errorf("before hooks assets: %w", err)
			}

			shopwareConstraint, err := extension.GetShopwareVersionConstraintForBuild(tempExt)
			if err != nil {
				return fmt.Errorf("get shopware version constraint: %w", err)
			}

			assetBuildConfig := extension.AssetBuildConfig{
				EnableAssetCaching: extCfg.Build.Zip.Assets.EnableAssetCaching,
				CleanupNodeModules: true,
				ShopwareRoot:       os.Getenv("SHOPWARE_PROJECT_ROOT"),
				ShopwareVersion:    shopwareConstraint,
			}
			if assetBuildConfig.ShopwareRoot != "" {
				assetBuildConfig.Executor = executor.NewLocal(assetBuildConfig.ShopwareRoot)
			}

			if err := extension.BuildAssetsForExtensions(cmd.Context(), extension.ConvertExtensionsToSources(cmd.Context(), []extension.Extension{tempExt}), assetBuildConfig); err != nil {
				return fmt.Errorf("building assets: %w", err)
			}

			if err := executeHooks(cmd.Context(), ext, extCfg.Build.Zip.Assets.AfterHooks, extDir); err != nil {
				return fmt.Errorf("after hooks assets: %w", err)
			}
		}

		if cmd.Flags().Changed("overwrite-app-backend-secret") {
			extCfg.Validation.Ignore = append(extCfg.Validation.Ignore, validation.ToolConfigIgnore{Identifier: "metadata.setup"})
			if err := extCfg.Dump(cmd.Context(), extDir); err != nil {
				return fmt.Errorf("dump extension config: %w", err)
			}
		}

		// Cleanup not wanted files
		if err := extension.CleanupExtensionFolder(extDir, extCfg.Build.Zip.Pack.Excludes.Paths); err != nil {
			return fmt.Errorf("cleanup package: %w", err)
		}

		if extensionReleaseMode {
			if err := extension.PrepareExtensionForRelease(cmd.Context(), extPath, extDir, ext); err != nil {
				return fmt.Errorf("prepare for release: %w", err)
			}
		}

		if err := extension.ResizeExtensionIcon(cmd.Context(), tempExt); err != nil {
			return fmt.Errorf("resize extension icon: %w", err)
		}

		version := getStringOnStringError(cmd.Flags().GetString("overwrite-version"))
		if version == "" && cmd.Flags().Changed("use-git-tag-as-version") {
			version = strings.TrimPrefix(tag, "v")
		}

		if err := extension.BuildModifier(ext, extDir, extension.BuildModifierConfig{
			AppBackendUrl:    getStringOnStringError(cmd.Flags().GetString("overwrite-app-backend-url")),
			AppBackendSecret: getStringOnStringError(cmd.Flags().GetString("overwrite-app-backend-secret")),
			Version:          version,
		}); err != nil {
			return fmt.Errorf("build modifier: %w", err)
		}

		fileName, _ := cmd.Flags().GetString("filename")

		if len(fileName) == 0 {
			fileName = fmt.Sprintf("%s-%s.zip", name, tag)
			if len(tag) == 0 {
				fileName = name + ".zip"
			}
		}

		outputDir, _ := cmd.Flags().GetString("output-directory")

		if len(outputDir) > 0 {
			if _, err := os.Stat(outputDir); os.IsNotExist(err) {
				if err := os.MkdirAll(outputDir, 0o755); err != nil {
					return fmt.Errorf("create output directory: %w", err)
				}
			}

			fileName = path.Join(outputDir, fileName)
		}

		if err := executeHooks(cmd.Context(), ext, extCfg.Build.Zip.Pack.BeforeHooks, extDir); err != nil {
			return fmt.Errorf("before hooks pack: %w", err)
		}

		writeSBOM, _ := cmd.Flags().GetBool("sbom")
		noSBOM, _ := cmd.Flags().GetBool("no-sbom")
		embedSBOM := !noSBOM

		// The sidecar is staged and only moved next to the ZIP once the ZIP was
		// written, so a failed run never pairs an old ZIP with a new SBOM.
		var sidecarPath, stagedSidecar string
		var sbomComponents int
		defer func() {
			if stagedSidecar != "" {
				_ = os.Remove(stagedSidecar)
			}
		}()

		if writeSBOM || embedSBOM {
			embeddedPath := filepath.Join(extDir, extension.DefaultExtensionSBOMOutput)

			var data []byte
			data, sbomComponents, err = generatePackageSBOM(cmd.Context(), extDir)
			if err == nil && embedSBOM {
				err = extension.WriteSBOMFile(embeddedPath, data)
			}

			if err != nil {
				// Only an SBOM the user asked for may fail the build. The
				// default one must not break packaging that worked before.
				if writeSBOM {
					return fmt.Errorf("cannot generate SBOM: %w", err)
				}

				logging.FromContext(cmd.Context()).Warnf("Packaging without an SBOM: %v. Use --no-sbom to skip the SBOM.", err)
				embedSBOM = false
			}

			if embedSBOM {
				logging.FromContext(cmd.Context()).Infof("Wrote SBOM with %d components to %s", sbomComponents, embeddedPath)
			} else if err := os.Remove(embeddedPath); err != nil && !os.IsNotExist(err) {
				// An SBOM left over from extension sbom would describe another build.
				return fmt.Errorf("cannot remove stale SBOM %s: %w", embeddedPath, err)
			}

			if writeSBOM {
				sidecarPath = strings.TrimSuffix(fileName, ".zip") + ".cdx.json"
				if stagedSidecar, err = extension.StageSBOMFile(sidecarPath, data); err != nil {
					return fmt.Errorf("cannot generate SBOM: %w", err)
				}
			}
		}

		// Generate checksums.json file before creating the zip
		if err := extension.GenerateChecksumJSON(cmd.Context(), extDir, ext); err != nil {
			return fmt.Errorf("generate checksum.json: %w", err)
		}

		if err := archiver.CreateZip(tempDir, fileName); err != nil {
			return fmt.Errorf("create zip file: %w", err)
		}

		logging.FromContext(cmd.Context()).Infof("Created file %s", fileName)

		if stagedSidecar != "" {
			if err := os.Rename(stagedSidecar, sidecarPath); err != nil {
				return fmt.Errorf("cannot write SBOM %s: %w", sidecarPath, err)
			}
			stagedSidecar = ""
			logging.FromContext(cmd.Context()).Infof("Wrote SBOM with %d components to %s", sbomComponents, sidecarPath)
		}

		return nil
	},
}

func init() {
	extensionRootCmd.AddCommand(extensionPackageCmd)
	extensionPackageCmd.Flags().BoolVar(&disableGit, "disable-git", false, "Package the working copy instead of a clean Git checkout (symlinks are skipped)")
	extensionPackageCmd.Flags().BoolVar(&extensionReleaseMode, "release", false, "Prepare a release build: generate the changelog if enabled and, for apps, remove the secret from manifest.xml")
	extensionPackageCmd.Flags().String("overwrite-app-backend-url", "", "Replace the scheme and host of the app backend URLs in manifest.xml (apps only)")
	extensionPackageCmd.Flags().String("overwrite-app-backend-secret", "", "Set the app secret in manifest.xml (apps only)")
	extensionPackageCmd.Flags().String("overwrite-version", "", "Set the extension version in the package")
	extensionPackageCmd.Flags().Bool("use-git-tag-as-version", false, "Use the Git tag (without a leading v) as the extension version")
	extensionPackageCmd.MarkFlagsMutuallyExclusive("use-git-tag-as-version", "disable-git")
	extensionPackageCmd.MarkFlagsMutuallyExclusive("use-git-tag-as-version", "overwrite-version")
	extensionPackageCmd.Flags().String("output-directory", "", "Directory for the ZIP file (created if missing)")
	extensionPackageCmd.Flags().String("git-commit", "", "Git commit hash, tag, or branch to package (default: the current tag or branch)")
	extensionPackageCmd.Flags().String("filename", "", "Name of the ZIP file (default: <name>-<tag>.zip when tagged, otherwise <name>.zip)")
	extensionPackageCmd.Flags().Bool("sbom", false, "Also write the CycloneDX SBOM next to the ZIP (<zip name>.cdx.json)")
	extensionPackageCmd.Flags().Bool("no-sbom", false, "Do not add a CycloneDX SBOM (sbom.cdx.json) to the extension inside the ZIP")

	extensionZipCmd := &cobra.Command{
		Use:        "zip path [branch]",
		Short:      extensionPackageCmd.Short,
		Long:       extensionPackageCmd.Long,
		Args:       extensionPackageCmd.Args,
		RunE:       extensionPackageCmd.RunE,
		Deprecated: deprecation.Message("2027-02-10", `"extension package"`),
	}
	extensionZipCmd.Flags().AddFlagSet(extensionPackageCmd.Flags())
	extensionRootCmd.AddCommand(extensionZipCmd)
}

// generatePackageSBOM returns the serialized SBOM of the packaged files and its
// number of components.
func generatePackageSBOM(ctx context.Context, extDir string) ([]byte, int, error) {
	// Reload, because BuildModifier may have written a new version to
	// manifest.xml after the extension was first read.
	ext, err := extension.GetExtensionByFolder(ctx, extDir)
	if err != nil {
		return nil, 0, err
	}

	bom, err := extension.GenerateSBOM(ctx, ext, extDir, extension.SBOMOptions{ToolVersion: cliversion.Version})
	if err != nil {
		return nil, 0, err
	}

	data, err := extension.MarshalSBOM(bom)
	if err != nil {
		return nil, 0, err
	}

	return data, len(bom.Components), nil
}

func getStringOnStringError(val string, _ error) string {
	return val
}

func executeHooks(ctx context.Context, ext extension.Extension, hooks []string, extDir string) error {
	env := []string{
		"EXTENSION_DIR=" + extDir,
		"ORIGINAL_EXTENSION_DIR=" + ext.GetPath(),
	}

	for _, hook := range hooks {
		hookCmd := exec.CommandContext(ctx, "sh", "-c", hook)
		hookCmd.Stdout = os.Stdout
		hookCmd.Stderr = os.Stderr
		hookCmd.Dir = extDir
		hookCmd.Env = append(os.Environ(), env...)
		err := hookCmd.Run()
		if err != nil {
			return err
		}
	}

	return nil
}

func copyOptions() cp.Options {
	return cp.Options{
		OnSymlink: func(string) cp.SymlinkAction {
			return cp.Skip
		},
	}
}
