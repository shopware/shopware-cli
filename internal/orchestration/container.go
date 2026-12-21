package orchestration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/shopware/shopware-cli/internal/cliversion"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/userconfig"
	"github.com/shopware/shopware-cli/logging"
)

const (
	// CLIImageEnv replaces the image that DefaultContainerOptions selects.
	CLIImageEnv = "SHOPWARE_CLI_TOOLING_IMAGE"
	// InCLIImageEnv is set for a CLI that runs in its image.
	InCLIImageEnv = "SHOPWARE_CLI_TOOLING_CONTEXT"
)

const (
	releaseImage = "ghcr.io/shopware/shopware-cli:"
	// developmentImage is built with "mise run docker-image" and exists in
	// no registry.
	developmentImage  = "shopware-cli:dev-php-"
	developmentBuild  = "dev"
	defaultPHPVersion = "8.3"

	containerHome       = "/home/shopware-cli"
	containerUserConfig = "/etc/shopware-cli/config.yaml"
)

// CLIImageProgramEntrypoint returns the entrypoint that starts any program of
// the CLI image by its name. It consists of the scripts that prepare PHP. The
// image's own entrypoint uses the same two and then always starts the CLI,
// see the Dockerfile. DefaultContainerOptions sets it.
func CLIImageProgramEntrypoint() []string {
	return []string{"/entrypoint", "/usr/local/bin/entrypoint.sh"}
}

// phpVersionPattern matches a PHP version that can be part of an image tag.
var phpVersionPattern = regexp.MustCompile(`^\d+\.\d+$`)

// DefaultContainerOptions describes a container of the CLI image for
// phpVersion. An empty version selects the default. Its entrypoint is
// CLIImageProgramEntrypoint, so commands such as php, composer, node and the
// CLI start by their name. A caller that clears the entrypoint gets the
// image's own one, which always starts the CLI. The container gets the CLI's
// settings, the user config, Composer's credentials and a home that keeps
// caches between runs. A caller adds its own mounts, such as a project. The
// home is created in the CLI's cache directory.
func DefaultContainerOptions(ctx context.Context, phpVersion string) (runtime.ContainerOptions, error) {
	if phpVersion != "" && !phpVersionPattern.MatchString(phpVersion) {
		return runtime.ContainerOptions{}, fmt.Errorf("cannot select the CLI image: %q is not a PHP version like %s", phpVersion, defaultPHPVersion)
	}

	home, err := containerHomeDir()
	if err != nil {
		return runtime.ContainerOptions{}, err
	}

	mounts := []runtime.ContainerMount{{Source: home, Target: containerHome}}

	if config, ok := userConfigMount(); ok {
		mounts = append(mounts, config)
	}

	credentials, ok, err := composerCredentialsMount(home)
	if err != nil {
		return runtime.ContainerOptions{}, err
	}

	if ok {
		mounts = append(mounts, credentials)
	}

	env, skipped := containerEnv()
	for _, name := range skipped {
		logging.FromContext(ctx).Warnf("Variable %q cannot be passed to the container and is skipped", name)
	}

	return runtime.ContainerOptions{
		Image:      cliImage(cliversion.Version, phpVersion),
		Entrypoint: CLIImageProgramEntrypoint(),
		Mounts:     mounts,
		Env:        env,
	}, nil
}

// InCLIImage reports whether this CLI runs in its image, where it must not
// start another container.
func InCLIImage() bool {
	return os.Getenv(InCLIImageEnv) != ""
}

// usesDevelopmentImage reports whether the defaults select the locally built
// image of a development build, which cannot be pulled.
func usesDevelopmentImage() bool {
	return strings.HasPrefix(cliImage(cliversion.Version, ""), developmentImage)
}

// cliImage returns the image for a CLI version and a PHP version. CLIImageEnv
// replaces it.
func cliImage(cliVersion, phpVersion string) string {
	if image := os.Getenv(CLIImageEnv); image != "" {
		return image
	}

	if phpVersion == "" {
		phpVersion = defaultPHPVersion
	}

	version := strings.TrimPrefix(cliVersion, "v")
	if version == "" || version == developmentBuild {
		return developmentImage + phpVersion
	}

	return releaseImage + version + "-php-" + phpVersion
}

// containerHomeDir creates and returns the directory mounted as the
// container's home. It lies in the CLI's cache directory, so caches survive a
// run. The engine would create a missing directory as root.
func containerHomeDir() (string, error) {
	home, err := filepath.Abs(filepath.Join(system.GetShopwareCliCacheDir(), "container-home"))
	if err != nil {
		return "", fmt.Errorf("cannot find cache directory for the container: %w", err)
	}

	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", fmt.Errorf("cannot create cache directory for the container: %w", err)
	}

	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return "", fmt.Errorf("cannot find cache directory for the container: %w", err)
	}

	return home, nil
}

// userConfigMount returns the read-only mount of the user config file, and
// false when the user has none.
func userConfigMount() (runtime.ContainerMount, bool) {
	path, err := userconfig.Path()
	if err != nil {
		return runtime.ContainerMount{}, false
	}

	path, err = filepath.Abs(path)
	if err != nil {
		return runtime.ContainerMount{}, false
	}

	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return runtime.ContainerMount{}, false
	}

	if info, err := os.Stat(resolved); err != nil || !info.Mode().IsRegular() {
		return runtime.ContainerMount{}, false
	}

	return runtime.ContainerMount{Source: resolved, Target: containerUserConfig, ReadOnly: true}, true
}
