package extension

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	adminSdk "github.com/shopware/shopware-cli/internal/admin-api"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/npm"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tui"
)

// storefrontHMRPatch is a Node preload (node --require) injected only when the
// storefront watcher runs behind the shared proxy. It rewrites the deprecated
// webpack hot-reload websocket target to the proxy hostname without touching
// the vendor code. See the file itself for the why.
//
//go:embed storefront_hmr_patch.cjs
var storefrontHMRPatch []byte

const (
	// StorefrontVitePort is the port used by Shopware's Storefront Vite server.
	StorefrontVitePort = 5175
)

const (
	// storefrontHMRPatchFile is where the preload is written inside the project
	// (under var/, which is bind-mounted into the container and disposable).
	storefrontHMRPatchFile = "var/shopware-cli-storefront-hmr.cjs"

	// storefrontProxyPort / storefrontAssetsPort are the container ports the
	// hot-proxy's two servers listen on: the HTML proxy and the asset+HMR
	// server. In proxy mode Traefik routes storefront-watch.<host> to the
	// former (websecure) and :<assets> to the latter (the sfassets entrypoint),
	// so these must match the routes in internal/docker/compose_proxy.go and
	// the Traefik entrypoint in internal/proxy/traefik.go.
	storefrontProxyPort  = 9998
	storefrontAssetsPort = 8443
)

type StorefrontWatcherOptions struct {
	ThemeID   string
	DomainURL string
	// ProxyHostname is the shared HTTPS hostname used by the watcher in proxy
	// mode. Empty keeps local-port access for the watcher.
	ProxyHostname string
	// VitePublicPort is the Docker host port used in Vite's origin.
	// Non-positive values use StorefrontVitePort.
	VitePublicPort int
}

// PrepareStorefrontWatcher runs the preparation steps and returns the selected
// storefront watcher process. When out is non-nil, preparation output is
// streamed to it so the steps are not silent while they run.
func PrepareStorefrontWatcher(ctx context.Context, projectRoot string, cmdExecutor executor.Executor, opts StorefrontWatcherOptions, in io.Reader, out io.Writer) (*executor.Process, error) {
	useVite := StorefrontUsesVite(projectRoot)
	dumpArgs, err := storefrontThemeDumpArgs(ctx, opts)
	if err != nil {
		return nil, failedStep(WatcherStepThemeSelect, err)
	}

	logStep(out, "Dumping features...")
	if err := runStep(ctx, cmdExecutor, out, "feature:dump"); err != nil {
		return nil, failedStep(WatcherStepFeatureDump, err)
	}

	if !useVite {
		activeOnly := "--active-only"
		if !themeCompileSupportsActiveOnly(projectRoot) {
			activeOnly = "-v"
		}

		logStep(out, "Compiling theme...")
		if err := runStep(ctx, cmdExecutor, out, "theme:compile", activeOnly); err != nil {
			return nil, failedStep(WatcherStepThemeCompile, err)
		}
	}

	logStep(out, "Dumping theme...")
	if err := runStorefrontThemeDump(ctx, cmdExecutor, in, out, dumpArgs...); err != nil {
		return nil, failedStep(WatcherStepThemeDump, err)
	}

	storefrontRelPath := PlatformRelPath(projectRoot, "Storefront", filepath.Join("Resources", "app", "storefront"))
	storefrontExecutor := cmdExecutor.WithRelDir(storefrontRelPath)

	dependency := "vite"
	if !useVite {
		dependency = "webpack-dev-server"
	}
	dependencyPath := PlatformPath(projectRoot, "Storefront", filepath.Join("Resources", "app", "storefront", "node_modules", dependency))
	if _, err := os.Stat(dependencyPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("checking storefront dependencies: %w", err)
		}
		logStep(out, "Installing npm dependencies (this can take a few minutes)...")
		if err := npm.InstallDependenciesStreamed(ctx, storefrontExecutor, npm.NonEmptyPackage, out); err != nil {
			return nil, failedStep(WatcherStepNPMInstall, err)
		}
	}

	env := map[string]string{
		"PROJECT_ROOT":    projectRoot,
		"STOREFRONT_ROOT": PlatformPath(projectRoot, "Storefront", ""),
	}

	if useVite {
		for key, value := range storefrontViteEnv(opts, cmdExecutor.Type()) {
			env[key] = value
		}
		return storefrontExecutor.WithEnv(env).NPMCommand(ctx, "run-script", "dev:server"), nil
	}

	if opts.ProxyHostname != "" {
		proxyEnv, err := storefrontProxyEnv(projectRoot, cmdExecutor, opts.ProxyHostname)
		if err != nil {
			return nil, failedStep(WatcherStepProxyEnv, err)
		}
		for k, v := range proxyEnv {
			env[k] = v
		}
	}

	return storefrontExecutor.WithEnv(env).NPMCommand(ctx, "run-script", "hot-proxy"), nil
}

// storefrontViteEnv configures Vite's listen host and browser-facing origin.
func storefrontViteEnv(opts StorefrontWatcherOptions, executorType string) map[string]string {
	listenHost := "127.0.0.1"
	if executorType == executor.TypeDocker {
		listenHost = "0.0.0.0"
	}

	env := map[string]string{
		"STOREFRONT_VITE_HOST": listenHost,
		// Keep the listen port aligned with the Docker container endpoint.
		"STOREFRONT_VITE_PORT": strconv.Itoa(StorefrontVitePort),
	}
	if opts.ProxyHostname != "" {
		env["STOREFRONT_VITE_ORIGIN"] = "https://" + opts.ProxyHostname
		env["__VITE_ADDITIONAL_SERVER_ALLOWED_HOSTS"] = opts.ProxyHostname
		return env
	}

	publicPort := StorefrontVitePort
	if executorType == executor.TypeDocker && opts.VitePublicPort > 0 {
		publicPort = opts.VitePublicPort
	}
	env["STOREFRONT_VITE_ORIGIN"] = "http://127.0.0.1:" + strconv.Itoa(publicPort)
	return env
}

// StorefrontUsesVite reports whether the package defines a Vite dev server
// script and Shopware is 6.7.17 or newer.
func StorefrontUsesVite(projectRoot string) bool {
	packageJSON := PlatformPath(projectRoot, "Storefront", filepath.Join("Resources", "app", "storefront", "package.json"))
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if data, err := os.ReadFile(packageJSON); err != nil ||
		json.Unmarshal(data, &pkg) != nil ||
		pkg.Scripts["dev:server"] == "" {
		return false
	}

	if _, err := os.Stat(filepath.Join(projectRoot, "composer.lock")); err != nil {
		return false
	}
	usesVite, err := shop.IsShopwareVersion(projectRoot, ">=6.7.17")
	return err == nil && usesVite
}

// storefrontProxyEnv writes the hot-reload websocket preload and returns the
// environment that runs the deprecated webpack hot-proxy through the shared
// proxy: the two servers bind their proxy ports, TLS is left to Traefik
// (STOREFRONT_SKIP_SSL_CERT), and the preload redirects the browser's HMR
// websocket to the proxy hostname.
func storefrontProxyEnv(projectRoot string, cmdExecutor executor.Executor, proxyHostname string) (map[string]string, error) {
	hostPatchPath := filepath.Join(projectRoot, storefrontHMRPatchFile)
	if err := os.MkdirAll(filepath.Dir(hostPatchPath), 0o755); err != nil {
		return nil, fmt.Errorf("preparing storefront watcher patch dir: %w", err)
	}
	if err := os.WriteFile(hostPatchPath, storefrontHMRPatch, 0o644); err != nil {
		return nil, fmt.Errorf("writing storefront watcher patch: %w", err)
	}

	return map[string]string{
		"PROXY_URL":                "https://" + proxyHostname,
		"STOREFRONT_PROXY_PORT":    strconv.Itoa(storefrontProxyPort),
		"STOREFRONT_ASSETS_PORT":   strconv.Itoa(storefrontAssetsPort),
		"STOREFRONT_SKIP_SSL_CERT": "true",
		"NODE_OPTIONS":             "--require " + cmdExecutor.NormalizePath(hostPatchPath),
		"SHOPWARE_CLI_HMR_WS_HOST": proxyHostname,
		"SHOPWARE_CLI_HMR_WS_PORT": strconv.Itoa(storefrontAssetsPort),
	}, nil
}

func storefrontThemeDumpArgs(ctx context.Context, opts StorefrontWatcherOptions) ([]string, error) {
	args := []string{"theme:dump"}
	if opts.ThemeID != "" {
		args = append(args, opts.ThemeID)
		if opts.DomainURL != "" {
			args = append(args, opts.DomainURL)
		}
	} else if !system.IsInteractionEnabled(ctx) {
		return nil, errors.New("theme selection requires interaction; pass --sales-channel <id> when using --no-interaction")
	}

	return args, nil
}

func runStorefrontThemeDump(ctx context.Context, e executor.Executor, in io.Reader, out io.Writer, args ...string) error {
	cmd := e.ConsoleCommand(ctx, args...)
	cmd.Cmd.Stdin = in
	if out != nil {
		return cmd.RunWithOutput(out)
	}

	return cmd.Run()
}

func themeCompileSupportsActiveOnly(projectRoot string) bool {
	themeFile := PlatformPath(projectRoot, "Storefront", "Theme/Command/ThemeCompileCommand.php")

	bytes, err := os.ReadFile(themeFile)
	if err != nil {
		return false
	}

	return strings.Contains(string(bytes), "active-only")
}

// SalesChannelSelect is the --sales-channel value that asks for an interactive pick.
const SalesChannelSelect = "select"

// ResolveStorefrontWatcherOptions picks the sales channel to watch and resolves its theme through the Admin API.
func ResolveStorefrontWatcherOptions(ctx context.Context, cmdExecutor executor.Executor, salesChannelID string) (StorefrontWatcherOptions, error) {
	client, err := cmdExecutor.AdminAPIClient(ctx)
	if err != nil {
		return StorefrontWatcherOptions{}, fmt.Errorf("--sales-channel requires Admin API access (set environments.<name>.admin_api in .config/shopware-project.yml or SHOPWARE_CLI_API_* env vars): %w", err)
	}

	apiCtx := adminSdk.NewApiContext(ctx)
	channels, err := client.SalesChannel.ListStorefront(apiCtx)
	if err != nil {
		return StorefrontWatcherOptions{}, fmt.Errorf("listing storefront sales channels: %w", err)
	}

	if len(channels) == 0 {
		return StorefrontWatcherOptions{}, errors.New("no storefront sales channels found")
	}

	picked, err := pickSalesChannel(ctx, channels, salesChannelID)
	if err != nil {
		return StorefrontWatcherOptions{}, err
	}

	theme, err := client.SalesChannel.FindThemeForSalesChannel(apiCtx, picked.Id)
	if err != nil {
		return StorefrontWatcherOptions{}, fmt.Errorf("resolving theme for sales channel %s: %w", picked.Name, err)
	}
	if theme == nil {
		return StorefrontWatcherOptions{}, fmt.Errorf("no theme assigned to sales channel %s", picked.Name)
	}

	out := StorefrontWatcherOptions{
		ThemeID: theme.Id,
	}
	if len(picked.Domains) > 0 {
		out.DomainURL = picked.Domains[0].Url
	}
	return out, nil
}

// pickSalesChannel returns the channel with the given ID, or lets the user choose one when the ID is empty or SalesChannelSelect.
func pickSalesChannel(ctx context.Context, channels []adminSdk.SalesChannel, salesChannelID string) (*adminSdk.SalesChannel, error) {
	if salesChannelID != "" && salesChannelID != SalesChannelSelect {
		for i, sc := range channels {
			if sc.Id == salesChannelID {
				return &channels[i], nil
			}
		}

		return nil, fmt.Errorf("sales channel %q not found or not a storefront", salesChannelID)
	}

	if !system.IsInteractionEnabled(ctx) {
		available := make([]string, len(channels))
		for i, sc := range channels {
			available[i] = fmt.Sprintf("%s (%s)", sc.Name, sc.Id)
		}

		return nil, fmt.Errorf("--sales-channel cannot prompt when interaction is disabled; pass --sales-channel=<id>, available: %s", strings.Join(available, ", "))
	}

	items := make([]tui.FilterSelectItem, len(channels))
	for i, sc := range channels {
		detail := ""
		if len(sc.Domains) > 0 {
			detail = sc.Domains[0].Url
		}
		items[i] = tui.FilterSelectItem{
			Label:  sc.Name,
			Detail: detail,
			Value:  sc.Id,
		}
	}

	chosenID, err := tui.FilterSelect(ctx,
		"Which sales channel should the storefront watcher target?",
		"Type to filter by name or domain.",
		items)
	if err != nil {
		return nil, err
	}

	for i, sc := range channels {
		if sc.Id == chosenID {
			return &channels[i], nil
		}
	}

	return nil, errors.New("no sales channel selected")
}
