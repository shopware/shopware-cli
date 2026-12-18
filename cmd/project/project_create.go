package project

import (
	"errors"
	"fmt"

	"github.com/shyim/go-composer/repository"
	"github.com/spf13/cobra"

	"github.com/shopware/shopware-cli/internal/deprecation"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/git"
	"github.com/shopware/shopware-cli/internal/proxy"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/logging"
)

const (
	// projectNameHelp is the help text shown under the project name input.
	projectNameHelp = "The name of the project directory to create (leave empty to use the current directory)"
)

// failed_step values of the command event, in the order the steps run; see docs/TELEMETRY.md.
const (
	createStepValidateComposeProjectName       = "validate_compose_project_name"
	createStepValidateDocker                   = "validate_docker"
	createStepValidatePHPVersion               = "validate_php_version"
	createStepPackagistFetchVersions           = "packagist_fetch_versions"
	createStepWizardQuestions                  = "wizard_questions"
	createStepWizardDockerCheck                = "wizard_docker_check"
	createStepWizardConfirm                    = "wizard_confirm"
	createStepPreflightResolveVersion          = "preflight_resolve_version"
	createStepPreflightValidateProjectSettings = "preflight_validate_project_settings"
	createStepPreflightPHPVersion              = "preflight_php_version"
	createStepPreflightDependencies            = "preflight_dependencies"
	createStepPreflightSecurityAdvisories      = "preflight_security_advisories"
	createStepPreflightIncompatibilities       = "preflight_incompatibilities"
	createStepScaffold                         = "scaffold"
	createStepComposerInstall                  = "composer_install"
	createStepComposerSecurityAdvisories       = "composer_security_advisories"
	createStepDockerSetup                      = "docker_setup"
	createStepDockerSetupWriteCompose          = "docker_setup_write_compose"
	createStepAppSecret                        = "app_secret"
	createStepWriteConfig                      = "write_config"
	createStepGitInit                          = "git_init"
)

const withAgenticCommerceFlag = "with-agentic-commerce"

// errCreateCancelled stops the creation when the user declines to continue.
var errCreateCancelled = tracking.NewCancelled("project creation cancelled")

type createOptions struct {
	projectFolder      string
	selectedVersion    string
	selectedDeployment string
	selectedCI         string
	// phpVersion is the major.minor PHP series the project uses: the Docker image
	// tag for Docker projects, the local PHP lookup otherwise. Persisted as-is.
	phpVersion string
	// phpVersionExplicit records that --php-version was passed, so the creation
	// form does not ask again.
	phpVersionExplicit bool
	// phpBinary is the local executable phpVersion resolved to; never persisted.
	phpBinary         string
	useDocker         bool
	initGit           bool
	withElasticsearch bool
	withAMQP          bool
	// withAgenticCommerce holds the user's choice until the preflight, and the
	// effective value after the version gate in ShopwareProjectScaffold.Normalize.
	withAgenticCommerce bool
	noAudit             bool
	// useLocalDomain serves the shop at a stable hostname
	// (<name>.<baseDomain>) through the shared proxy instead of a fixed port.
	// Only meaningful with Docker.
	useLocalDomain bool
	// composeProjectName, when set, is written to .env as COMPOSE_PROJECT_NAME
	// instead of the generated sw-<folder>-<hash> value.
	composeProjectName string
	// setupProxyNow runs the one-time machine setup (DNS + HTTPS trust, needs
	// sudo) inline during create, so the local domain works immediately. Set
	// only when the user opts in and the machine is not configured yet.
	setupProxyNow bool

	interactive             bool
	elasticsearchExplicit   bool
	agenticCommerceExplicit bool
	isVerbose               bool
}

func (o *createOptions) setPHP(installation system.PHPInstallation) {
	o.phpBinary = installation.Binary
	o.phpVersion = system.PHPVersionPin(installation.Version)
}

// clearPHP drops a resolved local PHP, e.g. when the form switches to Docker. An
// explicit --php-version is kept, since it applies to Docker projects too.
func (o *createOptions) clearPHP() {
	o.phpBinary = ""
	if !o.phpVersionExplicit {
		o.phpVersion = ""
	}
}

// resolveLocalDomainChoice derives the final local-domain settings from the
// individual inputs. Local domains require Docker, so useLocalDomain is always
// gated on useDocker regardless of how the choice was made (interactive or the
// --local-domain flag). setupProxyNow — which triggers the one-time sudo setup
// inline — is only ever true when the choice came from the interactive prompt
// (promptShown), so passing --local-domain never runs sudo without asking.
func resolveLocalDomainChoice(useDocker, wantLocalDomain, promptShown, machineSetupDone, setupNowAnswer bool) (useLocalDomain, setupProxyNow bool) {
	useLocalDomain = useDocker && wantLocalDomain
	setupProxyNow = useLocalDomain && promptShown && !machineSetupDone && setupNowAnswer
	return useLocalDomain, setupProxyNow
}

var projectCreateCmd = &cobra.Command{
	Use:   "create [name] [version]",
	Short: "Create and install a new Shopware 6 project",
	Args:  cobra.MaximumNArgs(2),
	ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return []string{}, cobra.ShellCompDirectiveFilterDirs
		}

		if len(args) == 1 {
			pkg, err := repository.New(packagistURL, nil).GetPackage(cmd.Context(), "shopware/core")
			if err != nil {
				return []string{}, cobra.ShellCompDirectiveNoFileComp
			}
			filteredVersions := shop.FilterInstallVersions(pkg.Versions)
			versions := make([]string, 0, len(filteredVersions)+2)
			versions = append(versions, shop.VersionLatest, shop.VersionTrunk)
			for _, v := range filteredVersions {
				versions = append(versions, v.String())
			}
			return versions, cobra.ShellCompDirectiveNoFileComp
		}

		return []string{}, cobra.ShellCompDirectiveNoFileComp
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		opts, err := parseCreateFlags(cmd, args)
		if err != nil {
			return err
		}

		// Fail fast when Docker is explicitly requested but unavailable, before
		// the network fetch and (interactive) wizard. The interactive Docker
		// question additionally blocks the Docker choice with guidance, and
		// validateAndPreflight keeps a final safety net.
		if cmd.PersistentFlags().Changed("docker") && opts.useDocker {
			if missing := dockerAvailabilityForCreate(cmd.Context()); len(missing) > 0 {
				return tracking.FailedAt(createStepValidateDocker, dockerUnavailableError(missing))
			}
		}

		if opts.phpVersionExplicit {
			if err := shop.ValidatePHPVersion(opts.phpVersion); err != nil {
				return tracking.FailedAt(createStepValidatePHPVersion, err)
			}
		}

		if opts.interactive {
			tui.PrintBanner()
		}

		pkg, err := repository.New(packagistURL, nil).GetPackage(cmd.Context(), "shopware/core")
		if err != nil {
			return tracking.FailedAt(createStepPackagistFetchVersions, err)
		}
		releases := pkg.Versions
		filteredVersions := shop.FilterInstallVersions(releases)

		if opts.interactive {
			if err := runCreateForm(cmd, &opts, releases, filteredVersions); err != nil {
				return err
			}
		} else {
			if err := applyNonInteractiveDefaults(&opts); err != nil {
				return err
			}
		}

		chosenVersion, phpConstraint, err := validateAndPreflight(cmd.Context(), &opts, releases, filteredVersions)
		if err != nil {
			return err
		}

		// Do the one-time machine setup up front (while the user is still at the
		// keyboard for the sudo prompt), before the long composer install. It is
		// best-effort: a blocked/declined sudo just means the domain resolves
		// once the user runs `project proxy setup` later.
		if opts.setupProxyNow {
			fmt.Println()
			fmt.Println(tui.BoldText.Render("Setting up local domains (one-time, needs sudo)"))
			_ = runInlineProxySetup(cmd.Context(), proxy.BaseDomain())
		}

		folder, err := scaffoldProject(cmd.Context(), &opts, chosenVersion)
		if err != nil {
			return tracking.FailedAt(createStepScaffold, err)
		}
		if err := installAndFinalize(cmd, &opts, phpConstraint, chosenVersion); err != nil {
			if errors.Is(err, executor.ErrDockerCleanup) {
				return err
			}
			return folder.Rollback(cmd.Context(), err)
		}
		if err := cmd.Context().Err(); err != nil {
			return folder.Rollback(cmd.Context(), err)
		}
		// Git is optional post-install work: preserve the completed project if it fails.
		if opts.initGit {
			logging.FromContext(cmd.Context()).Infof("Initializing Git repository")
			if err := git.Init(cmd.Context(), opts.projectFolder); err != nil {
				if cmd.Context().Err() != nil {
					return folder.Rollback(cmd.Context(), cmd.Context().Err())
				}
				return tracking.FailedAt(createStepGitInit, fmt.Errorf("cannot initialize git repository: %w", err))
			}
		}
		if err := cmd.Context().Err(); err != nil {
			return folder.Rollback(cmd.Context(), err)
		}
		printCreateSummary(cmd.Context(), &opts)
		if err := cmd.Context().Err(); err != nil {
			return folder.Rollback(cmd.Context(), err)
		}

		return nil
	},
}

// packagistURL is a package variable so tests can point the create flow at a
// local repository server instead of Packagist.
var packagistURL = repository.PackagistURL

func parseCreateFlags(cmd *cobra.Command, args []string) (createOptions, error) {
	useDocker, _ := cmd.PersistentFlags().GetBool("docker")
	withElasticsearch, _ := cmd.PersistentFlags().GetBool("with-elasticsearch")
	withAMQP, _ := cmd.PersistentFlags().GetBool("with-amqp")
	withAgenticCommerce, _ := cmd.PersistentFlags().GetBool(withAgenticCommerceFlag)
	noAudit, _ := cmd.PersistentFlags().GetBool("no-audit")
	initGit, _ := cmd.PersistentFlags().GetBool("git")
	localDomain, _ := cmd.PersistentFlags().GetBool("local-domain")
	versionFlag, _ := cmd.PersistentFlags().GetString("version")
	deploymentMethod, _ := cmd.PersistentFlags().GetString("deployment")
	ciSystem, _ := cmd.PersistentFlags().GetString("ci")
	phpVersion, _ := cmd.PersistentFlags().GetString("php-version")
	composeProjectName, _ := cmd.PersistentFlags().GetString("compose-project-name")
	if cmd.PersistentFlags().Changed("compose-project-name") {
		if err := shop.ValidateComposeProjectName(composeProjectName); err != nil {
			return createOptions{}, tracking.FailedAt(createStepValidateComposeProjectName, err)
		}
	}

	if cmd.PersistentFlags().Changed("without-elasticsearch") {
		withoutElasticsearch, _ := cmd.PersistentFlags().GetBool("without-elasticsearch")
		withElasticsearch = !withoutElasticsearch
	}
	elasticsearchExplicit := cmd.PersistentFlags().Changed("with-elasticsearch") || cmd.PersistentFlags().Changed("without-elasticsearch")

	isVerbose, _ := cmd.Flags().GetBool("verbose")

	opts := createOptions{
		useDocker:               useDocker,
		withElasticsearch:       withElasticsearch,
		withAMQP:                withAMQP,
		withAgenticCommerce:     withAgenticCommerce,
		noAudit:                 noAudit,
		initGit:                 initGit,
		useLocalDomain:          localDomain,
		composeProjectName:      composeProjectName,
		selectedVersion:         versionFlag,
		selectedDeployment:      deploymentMethod,
		selectedCI:              ciSystem,
		phpVersion:              phpVersion,
		phpVersionExplicit:      cmd.PersistentFlags().Changed("php-version"),
		interactive:             system.IsInteractionEnabled(cmd.Context()),
		elasticsearchExplicit:   elasticsearchExplicit,
		agenticCommerceExplicit: cmd.PersistentFlags().Changed(withAgenticCommerceFlag),
		isVerbose:               isVerbose,
	}

	if len(args) > 0 {
		opts.projectFolder = args[0]
	}
	if len(args) > 1 && opts.selectedVersion == "" {
		opts.selectedVersion = args[1]
	}

	return opts, nil
}

func applyNonInteractiveDefaults(opts *createOptions) error {
	if opts.projectFolder == "" {
		opts.projectFolder = "."
	}
	if opts.selectedVersion == "" {
		opts.selectedVersion = shop.VersionLatest
	}
	if opts.selectedDeployment == "" {
		opts.selectedDeployment = shop.DeploymentNone
	}
	if opts.selectedCI == "" {
		opts.selectedCI = shop.CINone
	}
	if !opts.elasticsearchExplicit {
		opts.withElasticsearch = true
	}
	// Local domains need Docker; drop the flag if Docker is off. Never run the
	// one-time sudo setup non-interactively.
	opts.useLocalDomain = opts.useDocker && opts.useLocalDomain
	opts.setupProxyNow = false
	return nil
}

func init() {
	projectRootCmd.AddCommand(projectCreateCmd)
	projectCreateCmd.PersistentFlags().Bool("docker", false, "Use Docker for the project environment")
	projectCreateCmd.PersistentFlags().Bool("with-elasticsearch", false, "Add Elasticsearch or OpenSearch support to the project (enabled by default in non-interactive mode)")
	projectCreateCmd.PersistentFlags().Bool("without-elasticsearch", false, "Remove Elasticsearch from the installation")
	_ = projectCreateCmd.PersistentFlags().MarkDeprecated("without-elasticsearch", deprecation.Message("2027-02-10", "--with-elasticsearch=false"))
	projectCreateCmd.PersistentFlags().Bool("with-amqp", false, "Add AMQP queue support via Symfony's Messenger component")
	projectCreateCmd.PersistentFlags().Bool(withAgenticCommerceFlag, true, "Add the Agentic Commerce plugin and make the shop AI discoverable on its first installation (Shopware 6.7.17 to 6.7.x)")
	projectCreateCmd.PersistentFlags().Bool("no-audit", false, "Continue when dependencies are blocked by known security advisories")
	projectCreateCmd.PersistentFlags().Bool("git", false, "Initialize a Git repository for a Shopware project")
	projectCreateCmd.PersistentFlags().Bool("local-domain", false, "Serve the Shopware project at a stable local hostname (<name>."+proxy.DefaultDomain+" by default) through the shared proxy instead of a port (requires Docker)")
	projectCreateCmd.PersistentFlags().String("version", "", "Shopware version to install (e.g. 6.6.0.0, latest, dev-trunk)")
	projectCreateCmd.PersistentFlags().String("deployment", "", "Deployment method to configure (none, container, deployer, platformsh, shopware-paas)")
	_ = projectCreateCmd.RegisterFlagCompletionFunc("deployment", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return []string{
			shop.DeploymentNone,
			shop.DeploymentContainer,
			shop.DeploymentDeployer,
			shop.DeploymentPlatformSH,
			shop.DeploymentShopwarePaaS,
		}, cobra.ShellCompDirectiveNoFileComp
	})
	projectCreateCmd.PersistentFlags().String("ci", "", "CI/CD system to configure (none, github, gitlab)")
	_ = projectCreateCmd.RegisterFlagCompletionFunc("ci", cobra.FixedCompletions([]string{shop.CINone, shop.CIGitHub, shop.CIGitLab}, cobra.ShellCompDirectiveNoFileComp))
	projectCreateCmd.PersistentFlags().String("php-version", "", "PHP version for the project (e.g. 8.4); uses the local PHP version for local projects or the image tag for Docker projects")
	projectCreateCmd.PersistentFlags().String("compose-project-name", "", "Compose project name written to .env (Docker default sw-<folder>-<hash>)")
	_ = projectCreateCmd.RegisterFlagCompletionFunc("php-version", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return shop.SupportedPHPVersions, cobra.ShellCompDirectiveNoFileComp
	})
}
