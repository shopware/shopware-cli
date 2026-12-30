package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	dockerpkg "github.com/shopware/shopware-cli/internal/docker"
	"github.com/shopware/shopware-cli/internal/envfile"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/proxy"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/logging"
)

func installAndFinalize(cmd *cobra.Command, opts *createOptions, phpConstraint *shop.PHPConstraint, chosenVersion string) error {
	ctx := cmd.Context()

	logging.FromContext(ctx).Infof("Installing dependencies")

	showSpinner := system.IsInteractionEnabled(ctx) && !opts.isVerbose

	composerInstallPHP := ""
	if opts.useDocker {
		// An explicitly requested version wins; otherwise pick the newest PHP the
		// selected Shopware release supports.
		composerInstallPHP = opts.phpVersion
		if composerInstallPHP == "" {
			composerInstallPHP = phpConstraint.HighestSupported()
			opts.phpVersion = composerInstallPHP
		}
		logging.FromContext(ctx).Infof("Using PHP %s for composer install", composerInstallPHP)
	} else if opts.phpBinary != "" {
		logging.FromContext(ctx).Infof("Using PHP %s (%s) for composer install", opts.phpVersion, opts.phpBinary)
	}

	if output, err := runComposerInstall(ctx, opts.projectFolder, opts.useDocker, showSpinner, composerInstallPHP, opts.phpBinary); err != nil {
		if ctx.Err() != nil || errors.Is(err, executor.ErrDockerCleanup) || !isComposerSecurityBlocked(output) || opts.noAudit {
			return tracking.FailedAt(createStepComposerInstall, err)
		}

		if err := handleSecurityBlockedInstall(ctx, opts, chosenVersion); err != nil {
			return tracking.FailedAt(createStepComposerSecurityAdvisories, err)
		}

		if _, err := runComposerInstall(ctx, opts.projectFolder, opts.useDocker, showSpinner, composerInstallPHP, opts.phpBinary); err != nil {
			return tracking.FailedAt(createStepComposerInstall, err)
		}
	}

	if opts.useDocker {
		env, err := dockerpkg.NewEnvironment(opts.projectFolder, dockerpkg.Options{PHP: dockerpkg.PHP{Version: composerInstallPHP}})
		if err != nil {
			return tracking.FailedAt(createStepDockerSetup, err)
		}
		if err := env.WriteCompose(); err != nil {
			return tracking.FailedAt(createStepDockerSetupWriteCompose, err)
		}
	}

	if err := envfile.MoveAppSecretToEnvLocal(opts.projectFolder); err != nil {
		return tracking.FailedAt(createStepAppSecret, err)
	}

	shopCfg := newProjectConfig(opts, composerInstallPHP, chosenVersion)

	// Serve the shop at a stable hostname through the shared proxy instead of a
	// port.
	if opts.useDocker && opts.useLocalDomain {
		url := "https://" + proxy.LocalDomainHostname(opts.projectFolder, proxy.BaseDomain())
		if env := shopCfg.Environments["local"]; env != nil {
			env.URL = url
		}
	}

	if err := shop.WriteConfig(shopCfg, opts.projectFolder); err != nil {
		return tracking.FailedAt(createStepWriteConfig, err)
	}

	return ctx.Err()
}

func newProjectConfig(opts *createOptions, composerInstallPHP, chosenVersion string) *shop.Config {
	shopCfg := shop.NewConfig()
	if opts.useDocker {
		shopCfg.Environments["local"].Type = "docker"
		shopCfg.Docker = &shop.ConfigDocker{
			PHP: &shop.ConfigDockerPHP{Version: composerInstallPHP},
		}
	} else if opts.phpVersion != "" {
		// The version, not the executable path: the same PHP lives elsewhere on
		// other machines, so later commands look it up locally.
		shopCfg.PHPVersion = opts.phpVersion
	}

	if opts.selectedDeployment == shop.DeploymentShopwarePaaS {
		shopCfg.ConfigDeployment = &shop.ConfigDeployment{
			OpenSearch: &shop.ConfigDeploymentOpenSearch{IndexOnInstall: true},
		}
	}

	if newShopwareProjectScaffold(opts, chosenVersion).AgenticCommerceEnabled() {
		shopCfg.EnableAgenticCommerceOnInstall()
	}

	return shopCfg
}

func printCreateSummary(ctx context.Context, opts *createOptions) {
	projectDisplay := opts.projectFolder
	if projectDisplay == "." {
		if wd, err := os.Getwd(); err == nil {
			projectDisplay = wd
		}
	}

	ciTemplate := ""
	switch opts.selectedCI {
	case shop.CIGitHub:
		ciTemplate = ".github/workflows/ci.yml"
	case shop.CIGitLab:
		ciTemplate = ".gitlab-ci.yml"
	}

	if !opts.interactive {
		logging.FromContext(ctx).Infof("Project created successfully in %s", projectDisplay)
		// Hints are useful without prompts too. Keep stdout untouched for pipes
		// and render plain text without querying the terminal for its background.
		fmt.Fprint(os.Stderr, tui.ProjectWorkflowGuideposts(ciTemplate, opts.useDocker, false))
		return
	}

	fmt.Println()
	fmt.Println(tui.GreenText.Render("✔ Setup complete in " + projectDisplay))

	if opts.useDocker {
		shopURL := "http://127.0.0.1:8000"
		if opts.useLocalDomain {
			shopURL = "https://" + proxy.LocalDomainHostname(opts.projectFolder, proxy.BaseDomain())
		}

		fmt.Println()
		fmt.Println(tui.SectionHeadingStyle.Render("Next steps"))
		fmt.Println()
		fmt.Printf("  %s  %s\n", tui.GreenText.Render("Start developing:"), tui.BoldText.Render(inProjectFolder(opts.projectFolder, "shopware-cli project dev")))
		if opts.useLocalDomain && !proxy.CheckResolverConfigured(proxy.BaseDomain()).Configured {
			fmt.Println()
			fmt.Println(tui.DimText.Render("  First time on this machine? Run ") + tui.BoldText.Render("shopware-cli project proxy setup") + tui.DimText.Render(" once (needs sudo)"))
			fmt.Println(tui.DimText.Render("  so the local domain resolves and its certificate is trusted."))
		}
		fmt.Println()
		fmt.Println(tui.SectionHeadingStyle.Render("Access your shop"))
		fmt.Println()
		fmt.Printf("  %s  %s\n", tui.GreenText.Render("Storefront:"), tui.BoldText.Render(shopURL))
		fmt.Printf("  %s  %s\n", tui.GreenText.Render("Admin:"), tui.BoldText.Render(shopURL+"/admin"))
		fmt.Printf("  %s  %s\n", tui.GreenText.Render("Credentials:"), tui.BoldText.Render("admin")+" / "+tui.BoldText.Render("shopware"))

		if opts.useLocalDomain {
			hostname := proxy.LocalDomainHostname(opts.projectFolder, proxy.BaseDomain())
			maybePrintWSLWindowsAccess(proxyBrowserHostnames(opts.projectFolder, hostname))
		}
	}

	if !opts.useDocker && hasDeploymentHelper(opts.projectFolder) {
		fmt.Println()
		fmt.Println(tui.SectionHeadingStyle.Render("Next steps"))
		fmt.Println()
		fmt.Printf("  %s  %s\n", tui.GreenText.Render("Configure:"), "set "+tui.BoldText.Render("DATABASE_URL")+" and "+tui.BoldText.Render("APP_URL")+" in "+tui.BoldText.Render(".env.local"))
		fmt.Printf("  %s  %s\n", tui.GreenText.Render("Install Shopware:"), tui.BoldText.Render(inProjectFolder(opts.projectFolder, deploymentHelperBinary+" run")))
	}

	fmt.Print(tui.ProjectWorkflowGuideposts(ciTemplate, opts.useDocker, true))

	if opts.selectedDeployment == shop.DeploymentContainer {
		fmt.Println()
		fmt.Println(tui.SectionHeadingStyle.Render("Deploy as a container"))
		fmt.Println()
		fmt.Printf("  %s  %s\n", tui.GreenText.Render("Dockerfile:"), tui.BoldText.Render("Dockerfile")+tui.DimText.Render(" (PHP "+opts.phpVersion+")"))
		fmt.Printf("  %s  %s\n", tui.GreenText.Render("Build:"), tui.BoldText.Render("docker build -t "+filepath.Base(projectDisplay)+" ."))
	}

	fmt.Println()
}

const deploymentHelperBinary = "vendor/bin/shopware-deployment-helper"

// hasDeploymentHelper reports whether composer installed the Deployment Helper,
// which Shopware releases before 6.5.8 do not get.
func hasDeploymentHelper(projectFolder string) bool {
	_, err := os.Stat(filepath.Join(projectFolder, deploymentHelperBinary))
	return err == nil
}

func inProjectFolder(projectFolder, command string) string {
	if projectFolder == "." {
		return command
	}
	// Without ./, cd searches CDPATH first and reads a leading hyphen as an option.
	if !filepath.IsAbs(projectFolder) && !strings.HasPrefix(projectFolder, "./") && !strings.HasPrefix(projectFolder, "../") {
		projectFolder = "./" + projectFolder
	}
	return fmt.Sprintf("cd %s && %s", shellQuote(projectFolder), command)
}

var shellSafeArgument = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellQuote leaves common folder names unquoted so the printed command stays readable.
func shellQuote(value string) string {
	if shellSafeArgument.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// isComposerSecurityBlocked reports whether composer output indicates that
// dependency resolution failed because packages affected by security
// advisories were blocked (composer >= 2.9 with audit blocking enabled).
// Composer also mentions advisories as a side note when resolution fails for
// another reason, such as a missing PHP extension; that does not count.
func isComposerSecurityBlocked(output string) bool {
	return strings.Contains(output, "but these were not loaded, because they are affected by security advisories")
}

// handleSecurityBlockedInstall is called when composer refused to install
// dependencies affected by security advisories. Interactively it asks the user
// whether to continue without audit blocking and rewrites composer.json with
// audit blocking disabled; non-interactively it fails with a --no-audit hint.
func handleSecurityBlockedInstall(ctx context.Context, opts *createOptions, chosenVersion string) error {
	if !opts.interactive {
		return fmt.Errorf("dependencies of Shopware %s are affected by known security advisories; re-run with --no-audit to proceed. We strongly recommend installing the Shopware Security plugin (https://store.shopware.com/en/swag136939272659f/shopware-6-security-plugin.html) which backports security fixes to older versions", chosenVersion)
	}

	var continueAnyway string
	if err := huh.NewForm(huh.NewGroup(
		tui.NewYesNo().
			Title(fmt.Sprintf("Dependencies of Shopware %s are affected by known security advisories", chosenVersion)).
			Description("Composer refused to install packages affected by security advisories. Continuing will disable composer's audit blocking (--no-audit) so installation can proceed. If you continue, we strongly recommend installing the Shopware Security plugin (https://store.shopware.com/en/swag136939272659f/shopware-6-security-plugin.html) which backports security fixes to older versions. Do you want to continue anyway?").
			Value(&continueAnyway),
	)).Run(); err != nil {
		return err
	}

	if continueAnyway == tui.No {
		return errCreateCancelled
	}

	opts.noAudit = true
	scaffold := newShopwareProjectScaffold(opts, chosenVersion)
	if err := scaffold.WriteComposerJson(ctx); err != nil {
		return err
	}

	logging.FromContext(ctx).Infof("Retrying installation with audit blocking disabled")
	return nil
}

// runComposerInstall installs the project dependencies. phpVersion selects the
// Docker image PHP version for Docker installs; phpBinary selects the local
// PHP executable for non-Docker installs (falling back to PHP_BINARY and the
// plain composer binary when empty). When Composer is not installed, a copy
// of the Composer PHAR is downloaded and used instead.
func runComposerInstall(ctx context.Context, projectFolder string, useDocker bool, showSpinner bool, phpVersion string, phpBinary string) (string, error) {
	var cmdInstall *exec.Cmd
	finish := func(err error) error { return err }

	if useDocker && !system.IsInsideContainer() {
		absProjectFolder, err := filepath.Abs(projectFolder)
		if err != nil {
			return "", err
		}

		dockerArgs := []string{
			"--pull=always",
			"-v", absProjectFolder + ":/app",
			"-w", "/app"}

		dockerArgs = append(dockerArgs, system.DockerRunUserArgs(absProjectFolder)...)

		if system.IsDockerMountable() {
			homeDir, err := os.UserHomeDir()
			if err == nil {
				composerDir := filepath.Join(homeDir, ".composer")
				_ = os.MkdirAll(composerDir, 0o755)
				dockerArgs = append(dockerArgs, "-v", composerDir+":/tmp/composer/")
			}
		}

		if phpVersion == "" {
			phpVersion = shop.SupportedPHPVersions[len(shop.SupportedPHPVersions)-1]
		}
		dockerArgs = append(dockerArgs,
			fmt.Sprintf("ghcr.io/shopware/docker-dev:php%s-node24-caddy", phpVersion),
			"composer", "install", "--no-interaction")

		cmdInstall, finish = executor.DockerRunCommand(ctx, dockerArgs...)
	} else {
		composerBinary, isPhar, err := system.ResolveComposer(ctx)
		if err != nil {
			return "", err
		}

		if phpBinary == "" {
			phpBinary = os.Getenv("PHP_BINARY")
		}

		switch {
		case phpBinary != "":
			cmdInstall = exec.CommandContext(ctx, phpBinary, composerBinary, "install", "--no-interaction")
		case isPhar:
			cmdInstall = exec.CommandContext(ctx, "php", composerBinary, "install", "--no-interaction")
		default:
			cmdInstall = exec.CommandContext(ctx, "composer", "install", "--no-interaction")
		}

		cmdInstall.Dir = projectFolder
	}

	var output bytes.Buffer

	if !showSpinner {
		cmdInstall.Stdin = os.Stdin
		cmdInstall.Stdout = io.MultiWriter(os.Stdout, &output)
		cmdInstall.Stderr = io.MultiWriter(os.Stderr, &output)

		err := cmdInstall.Run()
		return output.String(), finish(err)
	}

	cmdInstall.Stdout = &output
	cmdInstall.Stderr = &output

	err := tui.RunSpinnerWithLogs(ctx, "Installing dependencies", cmdInstall)
	return output.String(), finish(err)
}
