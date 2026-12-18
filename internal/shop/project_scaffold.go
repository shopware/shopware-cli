package shop

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/shyim/go-version"

	"github.com/shopware/shopware-cli/internal/docker"
	"github.com/shopware/shopware-cli/internal/envfile"
	"github.com/shopware/shopware-cli/logging"
)

const (
	CINone   = "none"
	CIGitHub = "github"
	CIGitLab = "gitlab"
)

//go:embed project_scaffold_static/deploy.php
var deployerTemplate string

//go:embed project_scaffold_static/github-ci.yml.tmpl
var githubCITemplate string

//go:embed project_scaffold_static/github-deploy.yml.tmpl
var githubDeployTemplate string

//go:embed project_scaffold_static/gitlab-ci.yml.tmpl
var gitlabCITemplate string

//go:embed project_scaffold_static/shopware-paas-application.yaml
var shopwarePaasAppTemplate string

//go:embed project_scaffold_static/Dockerfile.tmpl
var dockerfileTemplate string

//go:embed project_scaffold_static/dockerignore
var dockerignoreContent string

//go:embed project_scaffold_static/admin_worker.yaml
var adminWorkerConfig string

// agentsMD guides AI agents in a new shop. It is the same for every shop and
// names no Shopware version, so it stays correct after upgrades.
//
//go:embed project_scaffold_static/AGENTS.scaffold.md
var agentsMD string

// ShopwareProjectScaffold describes the files and directories of a new
// Shopware project. CLI concerns such as prompting, tracking, and detecting
// local tools intentionally live outside this type.
type ShopwareProjectScaffold struct {
	ProjectFolder       string
	Version             string
	DeploymentMethod    string
	CISystem            string
	PHPVersion          string
	UseDocker           bool
	UseElasticsearch    bool
	UseAMQP             bool
	UseAgenticCommerce  bool
	NoAudit             bool
	SymfonyCLIInstalled bool
	// ComposeProjectName, when set, is written to .env as COMPOSE_PROJECT_NAME
	// instead of the generated sw-<folder>-<hash> value.
	ComposeProjectName string
}

// Normalize applies project defaults and deployment-specific requirements.
func (s *ShopwareProjectScaffold) Normalize() {
	if s.DeploymentMethod == "" {
		s.DeploymentMethod = DeploymentNone
	}
	if s.CISystem == "" {
		s.CISystem = CINone
	}
	if s.DeploymentMethod == DeploymentShopwarePaaS {
		s.UseElasticsearch = true
	}
	if s.DeploymentMethod == DeploymentContainer && s.PHPVersion == "" {
		s.PHPVersion = SupportedPHPVersions[len(SupportedPHPVersions)-1]
	}
}

// AgenticCommerceEnabled reports whether the project gets the Agentic Commerce
// package and its install hook: requested and supported by the version.
func (s ShopwareProjectScaffold) AgenticCommerceEnabled() bool {
	return s.UseAgenticCommerce && SupportsAgenticCommerce(s.Version)
}

// Validate ensures the scaffold options and target folder are safe to use.
func (s ShopwareProjectScaffold) Validate() error {
	if err := ValidateProjectFolder(s.ProjectFolder); err != nil {
		return err
	}
	if s.Version == "" {
		return errors.New("project version must not be empty")
	}
	if err := ValidateDeploymentMethod(s.DeploymentMethod); err != nil {
		return err
	}
	if err := ValidateCISystem(s.CISystem); err != nil {
		return err
	}
	if s.ComposeProjectName == "" {
		return nil
	}

	return ValidateComposeProjectName(s.ComposeProjectName)
}

// Scaffold creates the initial project structure without installing its
// Composer dependencies. A failed scaffold removes everything it wrote.
func (s *ShopwareProjectScaffold) Scaffold(ctx context.Context) error {
	_, err := s.ScaffoldWithCleanup(ctx)
	return err
}

// ScaffoldWithCleanup returns the prepared folder so installation failures can
// roll back the same creation attempt. Validation failures never trigger cleanup.
func (s *ShopwareProjectScaffold) ScaffoldWithCleanup(ctx context.Context) (*ProjectFolder, error) {
	s.Normalize()
	folder, err := NewProjectFolder(s.ProjectFolder)
	if err != nil {
		return nil, err
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := folder.Prepare(); err != nil {
		return nil, folder.Rollback(ctx, err)
	}
	if err := s.scaffold(ctx); err != nil {
		return nil, folder.Rollback(ctx, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, folder.Rollback(ctx, err)
	}
	return folder, nil
}

func (s *ShopwareProjectScaffold) scaffold(ctx context.Context) error {
	logging.FromContext(ctx).Infof("Setting up Shopware %s", s.Version)

	if err := s.WriteComposerJson(ctx); err != nil {
		return err
	}

	name, err := resolveComposeProjectName(s.UseDocker, s.ProjectFolder, s.ComposeProjectName)
	if err != nil {
		return err
	}

	envContent := ""
	if name != "" {
		envContent = envfile.ComposeProjectNameEnvKey + "=" + name + "\n"
	}

	files := []struct {
		path    string
		content string
	}{
		{path: ".env", content: envContent},
		{path: ".env.local", content: envLocalContent(s.UseDocker)},
		{path: ".gitignore", content: "/.idea\n/.shopware-cli\n/vendor"},
		{path: "AGENTS.md", content: agentsMD},
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(s.ProjectFolder, file.path), []byte(file.content), os.ModePerm); err != nil {
			return err
		}
	}

	for _, path := range []string{
		filepath.Join("custom", "plugins"),
		filepath.Join("custom", "static-plugins"),
	} {
		if err := os.MkdirAll(filepath.Join(s.ProjectFolder, path), os.ModePerm); err != nil {
			return err
		}
	}

	// Disable the browser-based admin worker: the Docker environment then runs a
	// dedicated queue worker instead.
	if s.UseDocker && supportsDedicatedWorker(s.Version) {
		packagesDir := filepath.Join(s.ProjectFolder, "config", "packages")
		if err := os.MkdirAll(packagesDir, os.ModePerm); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(packagesDir, "admin_worker.yaml"), []byte(adminWorkerConfig), os.ModePerm); err != nil {
			return err
		}
	}

	if !s.UseDocker && s.SymfonyCLIInstalled {
		if err := os.WriteFile(filepath.Join(s.ProjectFolder, "php.ini"), []byte("memory_limit=512M"), os.ModePerm); err != nil {
			return err
		}
	}

	if err := s.setupDeployment(ctx); err != nil {
		return err
	}

	return setupCI(ctx, s.ProjectFolder, s.CISystem, s.DeploymentMethod, s.PHPVersion)
}

// WriteComposerJson (re)generates the project's composer.json from the
// scaffold options, e.g. to disable composer's audit blocking after the
// initial scaffold has been written.
func (s *ShopwareProjectScaffold) WriteComposerJson(ctx context.Context) error {
	composerJSON, err := GenerateComposerJson(ctx, ComposerJsonOptions{
		Version:            s.Version,
		RC:                 strings.Contains(s.Version, "rc"),
		UseElasticsearch:   s.UseElasticsearch,
		UseAMQP:            s.UseAMQP,
		UseAgenticCommerce: s.AgenticCommerceEnabled(),
		NoAudit:            s.NoAudit,
		DeploymentMethod:   s.DeploymentMethod,
	})
	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(s.ProjectFolder, "composer.json"), []byte(composerJSON), os.ModePerm)
}

// dedicatedWorkerConstraint is the Shopware version range whose Symfony (7.1+)
// supports the `messenger:consume --all` the Docker queue worker runs.
var dedicatedWorkerConstraint = version.MustConstraints(version.NewConstraint(">=6.6.4.0"))

// supportsDedicatedWorker reports whether the Docker queue worker works with the
// given Shopware version. Of the dev branches, only dev-trunk is known to be
// recent enough; the others keep the admin worker.
func supportsDedicatedWorker(rawVersion string) bool {
	v, err := version.NewVersion(rawVersion)
	if err != nil {
		return rawVersion == VersionTrunk
	}

	return dedicatedWorkerConstraint.Check(v)
}

func envLocalContent(useDocker bool) string {
	if useDocker {
		return docker.EnvLocalContent
	}

	return ""
}

func (s ShopwareProjectScaffold) setupDeployment(ctx context.Context) error {
	switch s.DeploymentMethod {
	case DeploymentDeployer:
		return os.WriteFile(filepath.Join(s.ProjectFolder, "deploy.php"), []byte(deployerTemplate), os.ModePerm)
	case DeploymentShopwarePaaS:
		return os.WriteFile(filepath.Join(s.ProjectFolder, "application.yaml"), []byte(shopwarePaasAppTemplate), os.ModePerm)
	case DeploymentContainer:
		return s.writeDockerfile(ctx)
	default:
		return nil
	}
}

// writeDockerfile generates the production Dockerfile and its .dockerignore,
// with both image stages pinned to the PHP the composer.lock was resolved with.
func (s ShopwareProjectScaffold) writeDockerfile(ctx context.Context) error {
	dockerfile, err := ProductionDockerfile(ProductionDockerfileOptions{PHPVersion: s.PHPVersion})
	if err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(s.ProjectFolder, "Dockerfile"), dockerfile, os.ModePerm); err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(s.ProjectFolder, ".dockerignore"), []byte(dockerignoreContent), os.ModePerm); err != nil {
		return err
	}

	logging.FromContext(ctx).Infof("Created Dockerfile for PHP %s", s.PHPVersion)

	return nil
}

func setupCI(ctx context.Context, projectFolder, ciSystem, deploymentMethod, phpVersion string) error {
	if phpVersion == "" {
		phpVersion = "8.4"
	}

	data := struct {
		Deployer   bool
		PHPVersion string
	}{
		Deployer:   deploymentMethod == DeploymentDeployer,
		PHPVersion: phpVersion,
	}

	switch ciSystem {
	case CIGitHub:
		if err := os.MkdirAll(filepath.Join(projectFolder, ".github", "workflows"), os.ModePerm); err != nil {
			return err
		}

		ciPath := filepath.Join(".github", "workflows", "ci.yml")
		if err := writeCITemplate(ctx, projectFolder, ciPath, githubCITemplate, data, githubTemplateDelims); err != nil {
			return err
		}

		if data.Deployer {
			deployPath := filepath.Join(".github", "workflows", "deploy.yml")
			return writeCITemplate(ctx, projectFolder, deployPath, githubDeployTemplate, data, githubTemplateDelims)
		}

	case CIGitLab:
		return writeCITemplate(ctx, projectFolder, ".gitlab-ci.yml", gitlabCITemplate, data, [2]string{"{{", "}}"})
	}

	return nil
}

// githubTemplateDelims keep GitHub's ${{ }} expressions literal, so the raw
// templates stay valid workflows that jactionlint can lint.
var githubTemplateDelims = [2]string{"[[", "]]"}

func writeCITemplate(ctx context.Context, projectFolder, ciPath, content string, data any, delims [2]string) error {
	tmpl, err := template.New(ciPath).Delims(delims[0], delims[1]).Parse(content)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(projectFolder, ciPath), buf.Bytes(), os.ModePerm); err != nil {
		return err
	}
	logging.FromContext(ctx).Infof("Created CI template %s", ciPath)

	return nil
}
