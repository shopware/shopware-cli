package dev

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dockerpkg "github.com/shopware/shopware-cli/internal/docker"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/proxy"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/shop/install"
	"github.com/shopware/shopware-cli/internal/shop/securityplugin"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

func TestMajorMinor(t *testing.T) {
	assert.Equal(t, "6.7", majorMinor("6.7.0.0"))
	assert.Equal(t, "6.6", majorMinor("6.6.10.19"))
	assert.Equal(t, "6.7", majorMinor("6.7"))
	assert.Equal(t, "", majorMinor("6"))
	assert.Equal(t, "", majorMinor(""))
}

func TestSecurityEndLevel(t *testing.T) {
	now := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)

	assert.Equal(t, securityEndOK, securityEndLevel(now.AddDate(2, 0, 0), now))
	assert.Equal(t, securityEndWarning, securityEndLevel(now.AddDate(0, 6, 0), now))
	assert.Equal(t, securityEndCritical, securityEndLevel(now.AddDate(0, 0, 10), now))
	assert.Equal(t, securityEndCritical, securityEndLevel(now.AddDate(0, 0, -1), now))
}

func TestSecurityEndRemaining(t *testing.T) {
	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)

	assert.Equal(t, "607 days left", securityEndRemaining(time.Date(2028, 2, 28, 0, 0, 0, 0, time.UTC), now))
	assert.Equal(t, "1 day left", securityEndRemaining(now.Add(36*time.Hour), now))
	assert.Equal(t, "expires today", securityEndRemaining(now.Add(12*time.Hour), now))
	assert.Equal(t, "expired", securityEndRemaining(now.Add(-1*time.Hour), now))
}

func TestOverviewBackgroundProcessesSection(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://localhost:8000", "admin", "shopware", "/tmp/project", nil, nil)
	m.loading = false
	m.width = 80
	m.height = 40

	// Hidden entirely when there are no background processes.
	assert.NotContains(t, m.View(m.width, m.height), "Background processing")

	m.background = []dockerpkg.BackgroundProcess{
		{
			Name:    "Queue worker",
			Running: true,
		},
		{
			Name:    "Scheduled tasks",
			Running: false,
		},
	}

	for _, width := range []int{120, 80} { // two-column and stacked layouts
		view := m.View(width, m.height)
		assert.Contains(t, view, "Background processing")
		assert.Contains(t, view, "Queue worker")
		assert.Contains(t, view, "running")
		assert.Contains(t, view, "Scheduled tasks")
		assert.Contains(t, view, "stopped")
		// Background processes use the same status dots as Setup health.
		assert.Contains(t, view, "●")
	}
}

func TestNewOverviewModel(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://localhost:8000", "admin", "shopware", "/tmp/project", nil, nil)

	assert.Equal(t, "docker", m.envType)
	assert.Equal(t, "http://localhost:8000", m.shopURL)
	assert.Equal(t, "http://localhost:8000/admin", m.adminURL)
	assert.Equal(t, "admin", m.username)
	assert.Equal(t, "shopware", m.password)
	assert.Equal(t, "/tmp/project", m.projectRoot)
	assert.True(t, m.loading)
}

func TestNewOverviewModel_AdminURLTrailingSlash(t *testing.T) {
	m := NewOverviewModel(t.Context(), "local", "http://localhost:8000/", "", "", "/tmp/project", nil, nil)

	assert.Equal(t, "http://localhost:8000/admin", m.adminURL)
}

func TestNewOverviewModel_EmptyURL(t *testing.T) {
	m := NewOverviewModel(t.Context(), "local", "", "", "", "/tmp/project", nil, nil)

	assert.Equal(t, "admin", m.adminURL)
}

func TestServicesLoadedMsg(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://localhost:8000", "", "", "/tmp/project", nil, nil)

	services := []dockerpkg.DiscoveredService{
		{
			Name:     "Adminer",
			URL:      "http://127.0.0.1:9080",
			Username: "root",
			Password: "root",
		},
		{
			Name: "Shopware",
			URL:  "http://localhost:8000",
		},
	}

	updated, cmd := m.Update(servicesLoadedMsg{
		services: services,
	})
	assert.Nil(t, cmd)
	assert.False(t, updated.loading)
	assert.Nil(t, updated.err)
	assert.Len(t, updated.services, 2)
	assert.Equal(t, "Adminer", updated.services[0].Name)
	assert.Equal(t, "root", updated.services[0].Username)
	assert.Equal(t, "Shopware", updated.services[1].Name)
}

func TestServicesLoadedMsg_UpdatesPortFromWebService(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://127.0.0.1:8000", "", "", "/tmp/project", nil, nil)

	updated, _ := m.Update(servicesLoadedMsg{
		webPort: 8002,
	})
	assert.Equal(t, "http://127.0.0.1:8002", updated.shopURL)
	assert.Equal(t, "http://127.0.0.1:8002/admin", updated.adminURL)
}

func TestServicesLoadedMsg_KeepsCustomHostWhenUpdatingPort(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://foo.localhost:8000", "", "", "/tmp/project", nil, nil)

	updated, _ := m.Update(servicesLoadedMsg{
		webPort: 8002,
	})
	assert.Equal(t, "http://foo.localhost:8002", updated.shopURL)
	assert.Equal(t, "http://foo.localhost:8002/admin", updated.adminURL)
}

func TestServicesLoadedMsg_NoWebPortKeepsURL(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://127.0.0.1:8000", "", "", "/tmp/project", nil, nil)

	updated, _ := m.Update(servicesLoadedMsg{})
	assert.Equal(t, "http://127.0.0.1:8000", updated.shopURL)
	assert.Equal(t, "http://127.0.0.1:8000/admin", updated.adminURL)
}

func TestResolveShopURL(t *testing.T) {
	assert.Equal(t, "http://127.0.0.1:8002", ResolveShopURL("http://127.0.0.1:8000", 8002))
	assert.Equal(t, "http://foo.localhost:8002", ResolveShopURL("http://foo.localhost:8000", 8002))
	// URL without an explicit port still gets the discovered port applied.
	assert.Equal(t, "http://foo.localhost:8002", ResolveShopURL("http://foo.localhost", 8002))
	// HTTPS and paths are preserved.
	assert.Equal(t, "https://shop.example.com:8443/", ResolveShopURL("https://shop.example.com/", 8443))

	// Unchanged when there is nothing to resolve.
	assert.Equal(t, "", ResolveShopURL("", 8002))
	assert.Equal(t, "http://127.0.0.1:8000", ResolveShopURL("http://127.0.0.1:8000", 0))
}

func TestServicesLoadedMsg_WithError(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://localhost:8000", "", "", "/tmp/project", nil, nil)

	updated, _ := m.Update(servicesLoadedMsg{
		err: assert.AnError,
	})
	assert.False(t, updated.loading)
	assert.Error(t, updated.err)
	assert.Empty(t, updated.services)
}

func TestViewShowsAccessTable(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://localhost:8000", "admin", "shopware", "/tmp/project", nil, nil)
	m.loading = false
	m.services = []dockerpkg.DiscoveredService{
		{
			Name:     "Adminer",
			URL:      "http://127.0.0.1:9080",
			Username: "root",
			Password: "root",
		},
		{
			Name: "Mailpit",
			URL:  "http://127.0.0.1:8025",
		},
	}

	for _, width := range []int{120, 80} { // two-column and stacked layouts
		view := m.View(width, 40)
		assert.Contains(t, view, "Access")
		assert.Contains(t, view, "Password / Auth")
		assert.Contains(t, view, "Shop Admin")
		assert.Contains(t, view, "http://localhost:8000/admin")
		assert.Contains(t, view, "shopware")
		assert.Contains(t, view, "Adminer")
		assert.Contains(t, view, "http://127.0.0.1:9080")
		assert.Contains(t, view, "root")
		// Services without credentials are marked as open.
		assert.Contains(t, view, "no auth")
	}
}

func TestViewAccessTableWithoutInstallation(t *testing.T) {
	m := NewOverviewModel(t.Context(), "docker", "http://localhost:8000", "", "", "/tmp/project", nil, nil)
	m.loading = false

	view := m.View(120, 40)
	assert.Contains(t, view, "Shop Admin")
	assert.Contains(t, view, "Admin credentials will appear here once Shopware is installed.")
	assert.NotContains(t, view, "no auth")
}

func TestRenderWatchers_DockerModeUsesConfiguredPorts(t *testing.T) {
	dir := t.TempDir()
	writeComposerLock(t, dir, "^8.2")
	cfg := &shop.Config{
		Docker: &shop.ConfigDocker{
			Services: shop.ConfigDockerServices{
				dockerpkg.ServiceWeb: {
					Ports: dockerpkg.Ports{
						dockerpkg.PortAdminWatcher:      15173,
						dockerpkg.PortStorefrontWatcher: dockerpkg.PortDisabled,
					},
				},
			},
		},
	}
	env, err := dockerpkg.NewEnvironment(dir, cfg.DockerOptions())
	require.NoError(t, err)

	m := NewOverviewModel(t.Context(), executor.TypeDocker, "", "", "", dir, nil, cfg)
	m.setEnvironment(env)
	m.adminWatchRunning = true
	m.adminWatchReady = true
	m.sfWatchRunning = true
	m.sfWatchReady = true

	view := m.renderWatchers()
	assert.Contains(t, view, "http://127.0.0.1:15173", "remapped host ports must be reflected in the URL")
	assert.NotContains(t, view, "http://127.0.0.1:9998", "disabled ports must not show a URL")
}

func TestRenderWatchers_ProxyModeUsesSubdomains(t *testing.T) {
	dir := t.TempDir()
	writeComposerLock(t, dir, "^8.2")
	env, err := dockerpkg.NewEnvironment(dir, dockerpkg.Options{
		Proxy: &dockerpkg.Proxy{
			Hostname: "my-shop.shopware.local",
		},
	})
	require.NoError(t, err)

	m := NewOverviewModel(t.Context(), executor.TypeDocker, "", "", "", dir, nil, &shop.Config{})
	m.setEnvironment(env)
	m.adminWatchRunning = true
	m.adminWatchReady = true
	m.sfWatchRunning = true
	m.sfWatchReady = true

	assert.Equal(t, "https://admin-watch.my-shop.shopware.local", m.adminWatchURL, "the readiness probe targets the proxy route")
	view := m.renderWatchers()
	assert.Contains(t, view, "https://admin-watch.my-shop.shopware.local")
	assert.Contains(t, view, "https://storefront-watch.my-shop.shopware.local")
}

func TestSetEnvironmentStorefrontViteSeparatesShopLinkAndProbeURL(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	dir := t.TempDir()
	testhelper.WriteFile(t, filepath.Join(dir, "composer.lock"), testhelper.ComposerLock(
		testhelper.LockPackage{
			Name:    "shopware/core",
			Version: "v6.7.17.0",
			Require: map[string]string{"php": "^8.2"},
		},
	))
	packagePath := filepath.Join(dir, "vendor", "shopware", "storefront", "Resources", "app", "storefront", "package.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(packagePath), 0o755))
	require.NoError(t, os.WriteFile(packagePath, []byte(`{"scripts":{"dev:server":"vite"}}`), 0o644))

	t.Run("fixed port mode", func(t *testing.T) {
		env, err := dockerpkg.NewEnvironment(dir, dockerpkg.Options{
			StorefrontUsesVite: true,
		})
		require.NoError(t, err)

		m := NewOverviewModel(t.Context(), executor.TypeDocker, "http://127.0.0.1:8000", "", "", dir, nil, nil)
		m.setEnvironment(env)

		assert.Equal(t, "http://127.0.0.1:8000", m.sfWatchURL)
		assert.Equal(t, "http://127.0.0.1:5175", m.sfWatchProbeURL)
	})

	t.Run("proxy mode", func(t *testing.T) {
		env, err := dockerpkg.NewEnvironment(dir, dockerpkg.Options{
			Proxy: &dockerpkg.Proxy{
				Hostname: "vite-shop.shopware.local",
			},
			StorefrontUsesVite: true,
		})
		require.NoError(t, err)

		cfg := &shop.Config{
			Environments: map[string]*shop.EnvironmentConfig{
				"local": {
					URL: "https://local-shop.shopware.local",
				},
				"staging": {
					URL: "https://staging-shop.shopware.local",
				},
			},
		}
		m := NewOverviewModel(t.Context(), executor.TypeDocker, "https://staging-shop.shopware.local", "", "", dir, nil, cfg)
		m.setEnvironment(env)

		assert.Equal(t, "https://staging-shop.shopware.local", m.sfWatchURL)
		assert.Equal(t, "https://storefront-watch.vite-shop.shopware.local", m.sfWatchProbeURL)
	})
}

func TestRenderWatchers_LocalModeIgnoresDockerPorts(t *testing.T) {
	dir := t.TempDir()

	// Shopware 6.6 without the ADMIN_VITE flag starts webpack-dev-server on
	// 8080 instead of Vite's 5173.
	adminApp := filepath.Join(dir, "vendor", "shopware", "administration", "Resources", "app", "administration")
	require.NoError(t, os.MkdirAll(adminApp, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(adminApp, "webpack.config.js"), []byte("module.exports = {}"), 0o644))

	cfg := &shop.Config{
		Docker: &shop.ConfigDocker{
			Services: shop.ConfigDockerServices{
				dockerpkg.ServiceWeb: {
					Ports: dockerpkg.Ports{dockerpkg.PortAdminWatcher: dockerpkg.PortDisabled},
				},
			},
		},
	}
	m := NewOverviewModel(t.Context(), executor.TypeLocal, "", "", "", dir, nil, cfg)
	m.adminWatchRunning = true
	m.adminWatchReady = true
	m.sfWatchRunning = true
	m.sfWatchReady = true

	view := m.renderWatchers()
	assert.Contains(t, view, "http://127.0.0.1:8080", "local mode must use the platform's dev server port, not docker.ports")
	assert.Contains(t, view, "http://127.0.0.1:9998")
}

func TestWatcherProxiedDetection(t *testing.T) {
	dir := t.TempDir()
	writeComposerLock(t, dir, "^8.2")
	env, err := dockerpkg.NewEnvironment(dir, dockerpkg.Options{
		Proxy: &dockerpkg.Proxy{
			Hostname: "my-shop.shopware.local",
		},
	})
	require.NoError(t, err)

	m := NewOverviewModel(t.Context(), executor.TypeDocker, "", "", "", dir, nil, &shop.Config{})
	assert.False(t, m.adminWatchProxied(), "no environment")
	m.setEnvironment(env)
	assert.True(t, m.adminWatchProxied())

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	assert.Empty(t, storefrontWatchOptions(dir, extension.StorefrontWatcherOptions{}).ProxyHostname, "not registered")

	reg := proxy.Registry{}
	reg.Upsert(proxy.ProjectEntry{
		ProjectRoot: proxy.CanonicalProjectRoot(dir),
		Hostname:    "my-shop.shopware.local",
	})
	require.NoError(t, reg.Save())
	assert.Equal(t, "storefront-watch.my-shop.shopware.local", storefrontWatchOptions(dir, extension.StorefrontWatcherOptions{}).ProxyHostname)
}

func TestRenderDomains_CertificateRowFollowsTrust(t *testing.T) {
	m := NewOverviewModel(t.Context(), executor.TypeDocker, "", "", "", t.TempDir(), nil, &shop.Config{})
	m.domainsSetupDone = true

	m.certTrusted = false
	assert.Contains(t, ansi.Strip(m.renderDomains()), "[ ] Local certificate trusted")

	m.certTrusted = true
	assert.Contains(t, ansi.Strip(m.renderDomains()), "[x] Local certificate trusted")
}

func TestProxyHealthChecks_OmittedWhenContextExpired(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	reg := proxy.Registry{}
	reg.Upsert(proxy.ProjectEntry{
		ProjectRoot: proxy.CanonicalProjectRoot(dir),
		Hostname:    "my-shop.shopware.local",
	})
	require.NoError(t, reg.Save())
	require.NotEmpty(t, registeredHostname(dir))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.Empty(t, proxyHealthChecks(ctx, dir), "a timed-out check must not report the setup as broken")
}

func TestRenderSecurityPlugin(t *testing.T) {
	m := OverviewModel{
		securityPluginLoading: true,
	}
	assert.Contains(t, ansi.Strip(m.renderSecurityPlugin()), "checking")

	m, _ = m.Update(securityPluginLoadedMsg{
		status: securityplugin.Status{
			State: securityplugin.StateMissing,
		},
	})
	missing := ansi.Strip(m.renderSecurityPlugin())
	assert.Contains(t, missing, securityplugin.Status{
		State: securityplugin.StateMissing,
	}.Label())
	assert.Equal(t, 1+len(m.securityPlugin.NextSteps()), strings.Count(missing, "\n"), "a status that needs action is followed by its next steps")

	upToDate := securityplugin.Status{
		State:   securityplugin.StateUpToDate,
		Version: "2.0.27",
		Latest:  "2.0.27",
	}
	m, _ = m.Update(securityPluginLoadedMsg{
		status: upToDate,
	})
	assert.Equal(t, 1, strings.Count(m.renderSecurityPlugin(), "\n"), "a status without a next step is a single row")
	assert.Contains(t, ansi.Strip(m.renderShopSection()), upToDate.Label())
}

func TestShopwareVersionLoadedStartsSecurityPluginCheck(t *testing.T) {
	m := OverviewModel{
		ctx:         t.Context(),
		projectRoot: t.TempDir(),
	}

	// Without a detectable version the plugin's presence is still checked.
	_, cmd := m.Update(shopwareVersionLoadedMsg{})

	require.NotNil(t, cmd)
}

func TestOverviewInstallWarningVisibleInBothLayouts(t *testing.T) {
	root := "/home/dev/projects/shop"
	marker := root + "/.shopware-cli/install/pending"
	warning := install.ClearPendingWarning(root, assert.AnError)

	for _, width := range []int{200, 120} {
		out := ansi.Strip(OverviewModel{
			installWarning: warning,
		}.renderContent(width))
		assert.Contains(t, out, marker, "wide layout, width %d", width)
	}

	// Stacked layout with a path longer than the column: the text wraps but no
	// part of the path is dropped.
	long := "/home/dev/a-rather-long-project-directory-name/with/many/nested/folders/shop"
	longMarker := long + "/.shopware-cli/install/pending"
	for _, width := range []int{60, 40} {
		out := ansi.Strip(OverviewModel{
			installWarning: install.ClearPendingWarning(long, assert.AnError),
		}.renderContent(width))
		flat := strings.Join(strings.Fields(out), "")
		assert.Contains(t, flat, longMarker, "narrow layout, width %d", width)
	}
}
