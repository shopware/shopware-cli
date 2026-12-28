package dev

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	endoflife "github.com/shyim/go-endoflife-api"

	dockerpkg "github.com/shopware/shopware-cli/internal/docker"
	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/proxy"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/shop/securityplugin"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tui"
	"github.com/shopware/shopware-cli/logging"
)

// Receiver convention for the tab models (Overview, Instance, Config):
// methods that return the model (Update/handleKey/activate/View and other
// pure reads) use value receivers; methods that mutate the model in place and
// return nothing or only a tea.Cmd (SetSize, start*/stop* streaming helpers)
// use pointer receivers.
type OverviewModel struct {
	// ctx is the CLI command context; tea.Cmd closures built by this model
	// derive their subprocess and HTTP contexts from it. See Model.ctx for why
	// bubbletea forces it onto the struct.
	ctx         context.Context //nolint:containedctx
	envType     string
	shopURL     string
	adminURL    string
	username    string
	password    string
	services    []dockerpkg.DiscoveredService
	background  []dockerpkg.BackgroundProcess
	projectRoot string
	executor    executor.Executor
	shopCfg     *shop.Config
	// env is the project's Docker dev environment, nil outside Docker. It is a
	// snapshot; setEnvironment refreshes it when the config changes.
	env                *dockerpkg.Environment
	loading            bool
	err                error
	width              int
	height             int
	adminWatchURL      string
	sfWatchURL         string
	adminWatchRunning  bool
	adminWatchStarting bool
	adminWatchReady    bool
	sfWatchRunning     bool
	sfWatchStarting    bool
	sfWatchReady       bool
	// adminWatchFailure and sfWatchFailure hold why a running watcher never
	// answered its readiness probe; empty while it is still expected to.
	adminWatchFailure string
	sfWatchFailure    string
	// proxyHost is the project's proxy hostname (empty for a non-proxy
	// project), resolved once at construction. Cached because the proxy-ness of
	// a project is fixed for the session and View runs on every frame — calling
	// proxy.RegisteredHostname (which reads registry.json and resolves
	// symlinks) per render would block the render loop.
	proxyHost string
	// domainsSetupDone is whether the DNS resolver from the one-time
	// `proxy setup` is configured. Drives the Domains block's domains row and
	// whether the `s` action is offered.
	domainsSetupDone bool
	// certTrusted is whether the system trusts the certificate the proxy serves
	// for proxyHost. Drives the Domains block's certificate row.
	certTrusted     bool
	shopwareVersion string
	securityEnd     time.Time
	// securityPlugin is the Security Plugin's status; securityPluginLoading is
	// set until the first check has finished.
	securityPlugin        securityplugin.Status
	securityPluginLoading bool
	health                []healthCheck
	healthLoading         bool
	audit                 shop.ComposerAudit
	auditErr              error
	auditLoading          bool
	// sfWatchProbeURL targets the watcher server. sfWatchURL is the link shown
	// to users, which is the shop itself when Vite injects its assets there.
	sfWatchProbeURL string
	// Instances: the projects registered with the shared proxy, with per-instance
	// status/memory/uptime and their combined memory. Shown only for proxy
	// projects, under Setup health.
	instancesLoading     bool
	instances            []proxy.InstanceInfo
	instancesCombinedMem int64
	cursor               int // watcher focus index: 0=Admin, 1=Storefront (↑/↓ move it)
	// scrollY is the vertical scroll offset (in lines) into the rendered report,
	// so the overview can be paged when it is taller than the viewport. The mouse
	// wheel (and pgup/pgdn/home/end) drive the scroll; the arrow keys stay bound
	// to watcher focus.
	scrollY int
	// installWarning is shown above the report for the rest of the session.
	installWarning string
}

// overviewBottomPadding is the blank space kept below the report so the last
// line is not flush against the viewport edge when scrolled to the bottom.
const overviewBottomPadding = 1

type servicesLoadedMsg struct {
	services   []dockerpkg.DiscoveredService
	background []dockerpkg.BackgroundProcess
	webPort    int
	err        error
}

type shopwareVersionLoadedMsg struct {
	version string
}

type securityEndLoadedMsg struct {
	securityEnd time.Time
}

type securityPluginLoadedMsg struct {
	status securityplugin.Status
}

// watcherHandle is shared between the goroutine running a watcher's preparation
// steps and the UI model. The goroutine stores the dev-server process on it once
// preparation succeeds, so the model can stop it later. Stopping before that
// cancels the preparation context so an in-flight prepare does not start an
// orphan dev server after the UI has marked the watcher as stopped.
type watcherHandle struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	process *executor.Process
	stopped bool
}

// begin returns the cancellable context for the preparation steps. If the
// watcher was already stopped before preparation started, the returned context
// is already cancelled.
func (h *watcherHandle) begin(parent context.Context) context.Context {
	ctx, cancel := context.WithCancel(parent)
	h.mu.Lock()
	h.cancel = cancel
	stopped := h.stopped
	h.mu.Unlock()
	if stopped {
		cancel()
	}
	return ctx
}

// set stores the started dev-server process. It reports whether the watcher was
// already stopped, in which case the caller must not keep the process running.
func (h *watcherHandle) set(p *executor.Process) (alreadyStopped bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return true
	}
	h.process = p
	return false
}

func (h *watcherHandle) isStopped() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stopped
}

func (h *watcherHandle) stop(ctx context.Context) {
	h.mu.Lock()
	h.stopped = true
	p := h.process
	cancel := h.cancel
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if p != nil {
		_ = p.Stop(ctx)
	}
}

type watcherStartedMsg struct {
	name   string
	handle *watcherHandle
	lines  <-chan string
	// proxied is whether the watcher runs through the shared proxy.
	proxied bool
}
type watcherStoppedMsg struct {
	name string
	err  error
}

// watcherRunningMsg is emitted when a watcher's preparation completes and the
// dev-server process is about to start. err is non-nil if preparation failed.
type watcherRunningMsg struct {
	name string
	err  error
}

// watcherProbeMsg carries the result of one readiness probe: ready is true
// once the watcher's URL actually answers. The webpack storefront watcher only
// binds its port after its first compile (a few seconds), during which the
// proxy returns 502 — so the URL is held back until a probe succeeds.
// Once the deadline passes without an answer, failure carries the reason of the
// last attempt and probing stops.
type watcherProbeMsg struct {
	name    string
	url     string
	since   time.Time
	ready   bool
	failure string
}

// watcherProbeInterval is how often a starting watcher's URL is polled until
// it serves.
const watcherProbeInterval = 750 * time.Millisecond

// watcherProbeDeadline bounds the polling: generous enough for a slow first
// storefront compile, yet a permanent misroute stops being "starting...".
const watcherProbeDeadline = 3 * time.Minute

// watcherProbeClient probes a watcher's own URL. TLS verification is skipped
// because the proxy serves a locally generated certificate the Go client does
// not trust, and this is only a local readiness check.
var watcherProbeClient = &http.Client{
	Timeout: 3 * time.Second,
	Transport: &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
		}, //nolint:gosec // local readiness probe against a self-signed dev cert
	},
}

// probeWatcher polls url once after a short delay and reports whether the
// watcher is serving yet, so the UI can hold back its URL until then. since is
// when probing began, which the deadline is measured from.
func probeWatcher(ctx context.Context, name, url string, since time.Time) tea.Cmd {
	return tea.Tick(watcherProbeInterval, func(time.Time) tea.Msg {
		msg := watcherProbeMsg{
			name:  name,
			url:   url,
			since: since,
		}

		reason := "invalid URL"
		if req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil); err == nil {
			resp, err := watcherProbeClient.Do(req)
			if err != nil {
				reason = err.Error()
			} else {
				_ = resp.Body.Close()
				msg.ready = resp.StatusCode < 500
				reason = url + " answers with " + resp.Status
			}
		}

		if !msg.ready && time.Since(since) > watcherProbeDeadline {
			msg.failure = reason
		}

		return msg
	})
}

// linkURL renders url as a clickable OSC 8 hyperlink in the shared link style.
// Terminals without hyperlink support show the plain styled URL instead.
func linkURL(url string) string {
	if url == "" {
		return ""
	}
	return tui.RenderStyledLink(url)
}

// watchLinkLabel returns a compact display label for a watcher URL, kept short
// enough for the narrow "User action" column while the full URL stays the click
// target. For proxy hostnames it is the leading label ("storefront-watch"); for
// plain local URLs it is host:port, where the port is the distinguishing part.
func watchLinkLabel(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}
	host := u.Hostname()
	if label, _, found := strings.Cut(host, "."); found && net.ParseIP(host) == nil {
		return label
	}
	return u.Host
}

// DeriveAdminURL returns the admin URL for the given shop URL by appending the
// "admin" path segment.
func DeriveAdminURL(shopURL string) string {
	adminURL := shopURL
	if adminURL != "" && !strings.HasSuffix(adminURL, "/") {
		adminURL += "/"
	}
	return adminURL + "admin"
}

func NewOverviewModel(ctx context.Context, envType, shopURL, username, password, projectRoot string, exec executor.Executor, shopCfg *shop.Config) OverviewModel {
	if ctx == nil {
		ctx = context.Background()
	}
	return OverviewModel{
		ctx:              ctx,
		envType:          envType,
		shopURL:          shopURL,
		adminURL:         DeriveAdminURL(shopURL),
		username:         username,
		password:         password,
		projectRoot:      projectRoot,
		executor:         exec,
		shopCfg:          shopCfg,
		adminWatchURL:    localAdminWatchURL(projectRoot),
		sfWatchURL:       localStorefrontWatchURL,
		sfWatchProbeURL:  localStorefrontWatchURL,
		proxyHost:        registeredHostname(projectRoot),
		domainsSetupDone: overviewSetupDone(projectRoot),
		certTrusted:      overviewCertTrusted(projectRoot),
		instancesLoading: registeredHostname(projectRoot) != "",
		loading:          true,
		healthLoading:    true,
		auditLoading:     true,

		securityPluginLoading: true,
	}
}

// registeredHostname is the project's proxy hostname for the dashboard's
// best-effort displays and health checks. A registry that cannot be read is
// treated as "not registered": the dashboard omits proxy information rather
// than failing, and the proxy health check reports the problem itself.
func registeredHostname(projectRoot string) string {
	host, _ := proxy.RegisteredHostname(projectRoot)
	return host
}

// overviewSetupDone reports whether the DNS resolver from the machine's
// one-time proxy setup is configured for a proxy project. Non-proxy projects
// report false (the Domains block is not shown for them anyway).
func overviewSetupDone(projectRoot string) bool {
	if registeredHostname(projectRoot) == "" {
		return false
	}

	baseDomain := proxy.DefaultDomain
	if settings, err := proxy.LoadSettings(); err == nil {
		baseDomain = settings.BaseDomain()
	}

	return proxy.CheckResolverConfigured(baseDomain).Configured
}

// overviewCertTrusted reports whether the system trusts the certificate the
// proxy serves for the project's hostname.
func overviewCertTrusted(projectRoot string) bool {
	hostname := registeredHostname(projectRoot)
	dir, err := proxy.StateDir()
	return hostname != "" && err == nil && proxy.CertificateTrusted(dir, hostname)
}

// localStorefrontWatchURL is the classic local hot-proxy port of the
// (deprecated) webpack storefront watcher outside the proxy.
const localStorefrontWatchURL = "http://127.0.0.1:9998"

// localAdminWatchURL returns the admin watcher's local dev-server URL outside
// the proxy: the port depends on the platform's build tooling (Vite or
// webpack-dev-server).
func localAdminWatchURL(projectRoot string) string {
	return fmt.Sprintf("http://127.0.0.1:%d", extension.AdminDevServerPort(projectRoot))
}

// setEnvironment adopts the project's Docker dev environment and resolves the
// visible watcher links and readiness probe URLs for its mode.
func (m *OverviewModel) setEnvironment(env *dockerpkg.Environment) {
	m.env = env
	m.adminWatchURL = localAdminWatchURL(m.projectRoot)
	m.sfWatchURL = localStorefrontWatchURL
	m.sfWatchProbeURL = localStorefrontWatchURL
	if env == nil {
		if !extension.StorefrontUsesVite(m.projectRoot) {
			return
		}

		m.sfWatchProbeURL = localStorefrontViteURL()
	} else {
		m.adminWatchURL = env.AdminWatchURL()
		m.sfWatchURL = env.StorefrontWatchURL()
		m.sfWatchProbeURL = m.sfWatchURL
		if !env.StorefrontUsesVite() {
			return
		}
	}

	if m.shopURL != "" {
		m.sfWatchURL = m.shopURL
	}
}

// localStorefrontViteURL returns the host URL of the Vite server outside Docker.
func localStorefrontViteURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", extension.StorefrontVitePort)
}

func (m OverviewModel) Init() tea.Cmd {
	cmds := []tea.Cmd{
		discoverServices(m.ctx, m.env),
		loadShopwareVersion(m.projectRoot),
		loadSetupHealth(m.ctx, m.projectRoot, m.executor),
	}
	if m.proxyHost != "" {
		cmds = append(cmds, loadInstances(m.ctx))
	}
	return tea.Batch(cmds...)
}

// instancesLoadedMsg carries the shared-proxy instance stats (per-instance
// status/memory/uptime plus combined memory), loaded asynchronously.
type instancesLoadedMsg struct {
	instances   []proxy.InstanceInfo
	combinedMem int64
}

// instancesTickMsg triggers a periodic re-count of running proxy instances, so
// the section reflects shops started or stopped from another terminal.
type instancesTickMsg struct{}

// instancesTimeout bounds the docker stats call so a slow daemon cannot leave
// the Instances section spinning forever.
const instancesTimeout = 10 * time.Second

// instancesRefreshInterval is how often the Instances count is refreshed while
// the overview is open.
const instancesRefreshInterval = 5 * time.Second

func loadInstances(parent context.Context) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, instancesTimeout)
		defer cancel()
		instances, combinedMem, _ := proxy.InstanceStats(ctx)
		return instancesLoadedMsg{
			instances:   instances,
			combinedMem: combinedMem,
		}
	}
}

// scheduleInstancesRefresh waits one interval and then asks for another count.
func scheduleInstancesRefresh() tea.Cmd {
	return tea.Tick(instancesRefreshInterval, func(time.Time) tea.Msg {
		return instancesTickMsg{}
	})
}

func (m *OverviewModel) SetSize(width, height int) {
	m.width = width
	m.height = height
}

type browserOpenedMsg struct{}

// stopWatcherRequestMsg flows from OverviewModel to Model so the parent can
// call stopWatcher (which needs access to the logs model and watcher map).
type stopWatcherRequestMsg struct{ name string }

// startStorefrontWatchRequestMsg flows from OverviewModel to Model so the parent
// can open the sales-channel picker (which needs the executor) before starting
// the storefront watcher, matching the command-palette flow.
type startStorefrontWatchRequestMsg struct{}

// runProxySetupRequestMsg flows from OverviewModel to Model so the parent can
// run the interactive `proxy setup` (sudo) via tea.ExecProcess, which pauses
// the whole program while the setup runs.
type runProxySetupRequestMsg struct{}

// proxySetupDoneMsg is emitted after the inline `proxy setup` finishes, so the
// Domains status and setup-health checks can refresh.
type proxySetupDoneMsg struct{}

func (m OverviewModel) Update(msg tea.Msg) (OverviewModel, tea.Cmd) {
	switch msg := msg.(type) {
	case servicesLoadedMsg:
		m.loading = false
		m.services = msg.services
		m.background = msg.background
		m.err = msg.err
		if msg.webPort != 0 {
			m.shopURL = ResolveShopURL(m.shopURL, msg.webPort)
			m.adminURL = DeriveAdminURL(m.shopURL)
		}
	case shopwareVersionLoadedMsg:
		m.shopwareVersion = msg.version
		// The plugin check runs without a version too: whether the plugin is
		// present does not depend on it, only the latest compatible version.
		cmds := []tea.Cmd{loadSecurityPlugin(m.ctx, m.projectRoot, msg.version, m.executor)}
		if msg.version != "" {
			cmds = append(cmds, loadSecurityEnd(m.ctx, msg.version))
		}
		return m, tea.Batch(cmds...)
	case securityEndLoadedMsg:
		m.securityEnd = msg.securityEnd
	case securityPluginLoadedMsg:
		m.securityPluginLoading = false
		m.securityPlugin = msg.status
	case setupHealthLoadedMsg:
		m.healthLoading = false
		m.health = msg.checks
	case composerAuditLoadedMsg:
		m.auditLoading = false
		m.audit = msg.audit
		m.auditErr = msg.err
	case instancesLoadedMsg:
		m.instancesLoading = false
		m.instances = msg.instances
		m.instancesCombinedMem = msg.combinedMem
		return m, scheduleInstancesRefresh()
	case instancesTickMsg:
		return m, loadInstances(m.ctx)
	case tea.MouseWheelMsg:
		return m.handleWheel(msg), nil
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m OverviewModel) focusCount() int {
	// Admin watcher + Storefront watcher
	return 2
}

// handleKey handles the overview's keyboard input: ↑/↓ move the watcher focus
// (enter activates it), while pgup/pgdn/home/end scroll the report. Plain scroll
// is primarily done with the mouse wheel (see Update), keeping the arrow keys
// free for watcher focus.
func (m OverviewModel) handleKey(msg tea.KeyPressMsg) (OverviewModel, tea.Cmd) {
	count := m.focusCount()

	switch tui.KeyString(msg) {
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < count-1 {
			m.cursor++
		}
	case "pgdown", "pgdn":
		m.scrollY = clampScroll(m.scrollY+m.pageStep(), m.maxScroll())
	case "pgup":
		m.scrollY = clampScroll(m.scrollY-m.pageStep(), m.maxScroll())
	case "home":
		m.scrollY = 0
	case "end":
		m.scrollY = m.maxScroll()
	case "s":
		// Run the one-time machine setup (DNS + HTTPS trust) for a proxy
		// project that has not been set up yet.
		if m.proxyHost != "" && !m.domainsSetupDone {
			return m, func() tea.Msg { return runProxySetupRequestMsg{} }
		}
	case "enter":
		return m.activate()
	}
	return m, nil
}

// mouseWheelStep is how many lines one mouse-wheel notch scrolls the report.
const mouseWheelStep = 3

// handleWheel scrolls the report in response to the mouse wheel, so the overview
// is scrollable without stealing the arrow keys from watcher focus.
func (m OverviewModel) handleWheel(msg tea.MouseWheelMsg) OverviewModel {
	// Only the wheel buttons scroll; the remaining mouse buttons are handled elsewhere.
	//nolint:exhaustive
	switch msg.Button {
	case tea.MouseWheelUp:
		m.scrollY = clampScroll(m.scrollY-mouseWheelStep, m.maxScroll())
	case tea.MouseWheelDown:
		m.scrollY = clampScroll(m.scrollY+mouseWheelStep, m.maxScroll())
	}
	return m
}

// pageStep is how many lines pgup/pgdn scroll: nearly a full viewport, keeping
// a couple of lines of overlap for orientation.
func (m OverviewModel) pageStep() int {
	return max(1, m.height-2)
}

func (m OverviewModel) activate() (OverviewModel, tea.Cmd) {
	switch m.cursor {
	case 0: // Admin watcher
		if m.adminWatchRunning {
			return m, func() tea.Msg {
				return stopWatcherRequestMsg{
					name: watcherAdmin,
				}
			}
		}
		if !m.adminWatchStarting {
			m.adminWatchStarting = true
			return m, m.startAdminWatch()
		}
	case 1: // Storefront watcher
		if m.sfWatchRunning {
			return m, func() tea.Msg {
				return stopWatcherRequestMsg{
					name: watcherStorefront,
				}
			}
		}
		if !m.sfWatchStarting {
			return m, func() tea.Msg { return startStorefrontWatchRequestMsg{} }
		}
	}
	return m, nil
}

func openInBrowser(ctx context.Context, url string) tea.Cmd {
	return func() tea.Msg {
		_ = system.OpenURL(ctx, url)
		return browserOpenedMsg{}
	}
}

// overviewTwoColumnMinWidth is the tab width below which the overview falls
// back to a single stacked column instead of the report/user-action split. It
// leaves the left column enough room for a default Access row (~64 cells), so
// the table does not wrap into the right column.
const overviewTwoColumnMinWidth = 110

// overviewRightColumnWidth is the inner width of the "User action" column.
const overviewRightColumnWidth = 32

func (m OverviewModel) View(width, height int) string {
	content := m.renderContent(width) + strings.Repeat("\n", overviewBottomPadding)

	lines := strings.Split(content, "\n")
	if height <= 0 || len(lines) <= height {
		return content
	}

	// Show a height-tall window into the report, offset by the (clamped) scroll
	// position, so a report taller than the viewport can be paged instead of
	// being cut off at the bottom.
	offset := clampScroll(m.scrollY, len(lines)-height)
	return strings.Join(lines[offset:offset+height], "\n")
}

// renderContent builds the full overview report (two-column when wide enough,
// stacked otherwise), independent of scrolling.
func (m OverviewModel) renderContent(width int) string {
	usable := width - 8
	if width < overviewTwoColumnMinWidth {
		return m.renderStacked(usable)
	}

	leftWidth := usable - overviewRightColumnWidth - 3

	return tui.NewTwoColumn(tui.TwoColumnOptions{
		Width:     usable,
		LeftWidth: leftWidth,
		Left:      m.renderProjectReport(leftWidth),
		Right:     m.renderUserActions(),
	}).Render()
}

// contentHeight returns the number of lines the report currently renders to,
// including the bottom padding, so scrolling can be clamped to it.
func (m OverviewModel) contentHeight() int {
	return len(strings.Split(m.renderContent(m.width), "\n")) + overviewBottomPadding
}

// maxScroll is the largest valid scroll offset for the current content and
// viewport height (0 when everything fits).
func (m OverviewModel) maxScroll() int {
	return max(0, m.contentHeight()-m.height)
}

// clampScroll bounds a scroll offset to [0, maxOffset].
func clampScroll(v, maxOffset int) int {
	if maxOffset < 0 {
		maxOffset = 0
	}
	if v < 0 {
		return 0
	}
	if v > maxOffset {
		return maxOffset
	}
	return v
}

// renderProjectReport renders the left column: the readonly project details
// and setup report.
func (m OverviewModel) renderProjectReport(width int) string {
	divider := tui.SectionDivider(width)

	var s strings.Builder
	s.WriteString(m.renderInstallWarning(width))
	s.WriteString(m.renderShopSection())
	s.WriteString(divider)
	s.WriteString(m.renderAccess())
	if len(m.background) > 0 {
		s.WriteString(divider)
		s.WriteString(tui.TitleStyle.Render("Background processing"))
		s.WriteString("\n")
		s.WriteString(m.renderBackgroundProcesses())
	}
	s.WriteString(divider)
	s.WriteString(m.renderSetupHealth())
	if m.audit.Count() > 0 {
		s.WriteString(divider)
		s.WriteString(m.renderComposerAdvisories())
	}
	if m.proxyHost != "" {
		s.WriteString(divider)
		s.WriteString(m.renderInstances())
	}
	return s.String()
}

// renderInstances lists the projects registered with the shared proxy as a
// small table (project + url, status, memory, uptime) with a running-count and
// combined-memory summary. Only rendered for proxy projects.
func (m OverviewModel) renderInstances() string {
	var s strings.Builder
	s.WriteString(tui.TitleStyle.Render("Proxy instances"))
	s.WriteString("\n")
	s.WriteString(helpStyle.Render("Projects registered with the local proxy. Each instance is isolated."))
	s.WriteString("\n\n")

	if m.instancesLoading {
		s.WriteString("  " + helpStyle.Render("loading...") + "\n")
		return s.String()
	}
	if len(m.instances) == 0 {
		s.WriteString("  " + helpStyle.Render("No projects registered yet.") + "\n")
		return s.String()
	}

	running := 0
	for _, in := range m.instances {
		if in.Running {
			running++
		}
	}

	greenDot := lipgloss.NewStyle().Foreground(tui.SuccessColor).Render("●")
	summary := fmt.Sprintf("%s %s", greenDot, tui.BoldText.Render(fmt.Sprintf("%d running", running)))
	if m.instancesCombinedMem > 0 {
		summary += tui.DimText.Render("  ·  Combined memory (approx.): ") + tui.BoldText.Render("~"+formatBytes(m.instancesCombinedMem))
	}
	s.WriteString("  " + summary + "\n\n")

	nameWidth := lipgloss.Width("Project")
	for _, in := range m.instances {
		nameWidth = max(nameWidth, lipgloss.Width(in.Name))
	}
	nameStyle := lipgloss.NewStyle().Width(nameWidth + 2)
	statusStyle := lipgloss.NewStyle().Width(10)
	memStyle := lipgloss.NewStyle().Width(11)

	dim := tui.DimStyle
	s.WriteString("  " + lipgloss.NewStyle().Width(2).Render("") +
		nameStyle.Render(dim.Render("Project")) +
		statusStyle.Render(dim.Render("Status")) +
		memStyle.Render(dim.Render("Memory")) +
		dim.Render("Uptime") + "\n")

	for i, in := range m.instances {
		// A blank line between instances keeps the two-line rows (name + url)
		// from running together.
		if i > 0 {
			s.WriteString("\n")
		}

		dot := greenDot
		status := lipgloss.NewStyle().Foreground(tui.SuccessColor).Render("running")
		mem := formatBytes(in.MemBytes)
		uptime := formatUptime(in.Uptime)
		if !in.Running {
			dot = tui.DimStyle.Render("●")
			status = tui.DimStyle.Render("stopped")
			mem = tui.DimStyle.Render("—")
			uptime = tui.DimStyle.Render("—")
		}

		fmt.Fprintf(&s, "  %s %s%s%s%s\n",
			dot, nameStyle.Render(in.Name), statusStyle.Render(status), memStyle.Render(mem), uptime)
		if in.URL != "" {
			s.WriteString("    " + linkURL(in.URL) + "\n")
		}
	}

	s.WriteString("\n  " + helpStyle.Render("Memory is approximate — reported per proxy process; per-project usage is estimated.") + "\n")
	return s.String()
}

// formatUptime renders a duration as a compact uptime like "1h 24m" (or "3d 2h",
// "45m"). Non-positive durations render as an em dash.
func formatUptime(d time.Duration) string {
	if d <= 0 {
		return "—"
	}

	d = d.Round(time.Minute)
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	minutes := int(d.Minutes()) % 60

	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes)
	default:
		return fmt.Sprintf("%dm", minutes)
	}
}

// formatBytes renders a byte count as a human-readable size (e.g. "1.9 GB").
func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

// renderUserActions renders the right column: everything the user can act on.
func (m OverviewModel) renderUserActions() string {
	var s strings.Builder
	s.WriteString(tui.SectionTitleStyle.Render("User action"))
	s.WriteString("\n\n")
	if m.proxyHost != "" {
		s.WriteString(m.renderDomains())
		s.WriteString("\n")
	}
	s.WriteString(m.renderWatchers())
	return s.String()
}

// renderDomains shows that the project is served at a stable local hostname
// through the shared proxy, plus the one-time machine setup status (DNS +
// trusted HTTPS). When the setup is still pending it offers the `s` action to
// run it. Only rendered for proxy projects.
func (m OverviewModel) renderDomains() string {
	var s strings.Builder
	s.WriteString(tui.TitleStyle.Render("Local domains enabled"))
	s.WriteString("\n")

	// The DNS resolver and the trusted certificate both come from the one-time
	// `proxy setup`. A done row shows a green checkmark; a pending row is dimmed
	// with an empty checkbox, so it never reads as already configured. The `s`
	// action runs the setup.
	rows := []struct {
		label string
		done  bool
	}{
		{"Default domains configured", m.domainsSetupDone},
		{"Local certificate trusted", m.certTrusted},
	}
	for _, row := range rows {
		if row.done {
			check := lipgloss.NewStyle().Foreground(tui.SuccessColor).Render("x")
			fmt.Fprintf(&s, "  [%s] %s\n", check, row.label)
		} else {
			fmt.Fprintf(&s, "  %s %s\n", tui.DimStyle.Render("[ ]"), tui.DimStyle.Render(row.label))
		}
	}

	if !m.domainsSetupDone {
		fmt.Fprintf(&s, "  %s\n", tui.DimStyle.Render("press s to set up (needs sudo)"))
	}

	return s.String()
}

func (m OverviewModel) renderInstallWarning(width int) string {
	if m.installWarning == "" {
		return ""
	}
	return warnStyle.Width(width).Render(m.installWarning) + "\n\n"
}

// renderStacked is the single-column fallback for narrow terminals, keeping
// every section of the two-column layout.
func (m OverviewModel) renderStacked(width int) string {
	divider := tui.SectionDivider(width)

	var s strings.Builder
	s.WriteString(m.renderInstallWarning(width))
	s.WriteString(m.renderShopSection())
	s.WriteString(divider)
	s.WriteString(m.renderAccess())
	if len(m.background) > 0 {
		s.WriteString(divider)
		s.WriteString(tui.TitleStyle.Render("Background processing"))
		s.WriteString("\n")
		s.WriteString(m.renderBackgroundProcesses())
	}
	s.WriteString(divider)
	if m.proxyHost != "" {
		s.WriteString(m.renderDomains())
		s.WriteString("\n")
	}
	s.WriteString(m.renderWatchers())
	s.WriteString(divider)
	s.WriteString(m.renderSetupHealth())
	if m.audit.Count() > 0 {
		s.WriteString(divider)
		s.WriteString(m.renderComposerAdvisories())
	}
	if m.proxyHost != "" {
		s.WriteString(divider)
		s.WriteString(m.renderInstances())
	}
	return s.String()
}

func (m OverviewModel) renderShopSection() string {
	var s strings.Builder
	s.WriteString(tui.TitleStyle.Render("Shop"))
	s.WriteString("\n")
	if m.shopwareVersion != "" {
		s.WriteString(tui.KVRow("Version", valueStyle.Render(m.shopwareVersion)))
	}
	if !m.securityEnd.IsZero() {
		s.WriteString(tui.KVRow("Security updates", renderSecurityEnd(m.securityEnd, time.Now())))
	}
	s.WriteString(m.renderSecurityPlugin())
	s.WriteString(m.renderComposerAuditRow())
	s.WriteString(tui.KVRow("Environment", activeBadgeStyle.Render(m.envType)))
	s.WriteString(tui.KVRow("Shop URL", linkURL(m.shopURL)))
	s.WriteString(tui.KVRow("Admin URL", linkURL(m.adminURL)))
	return s.String()
}

// accessRow is one line of the Access table: a reachable service with its URL
// and credentials. noAuth marks services that are open without credentials, as
// opposed to credentials that are simply not known yet.
type accessRow struct {
	name     string
	url      string
	username string
	password string
	noAuth   bool
}

// renderAccess renders the Access table: the Shop Admin login first, followed
// by every discovered auxiliary service with its credentials.
func (m OverviewModel) renderAccess() string {
	rows := []accessRow{{
		name:     "Shop Admin",
		url:      m.adminURL,
		username: m.username,
		password: m.password,
	}}
	for _, service := range m.services {
		rows = append(rows, accessRow{
			name:     service.Name,
			url:      service.URL,
			username: service.Username,
			password: service.Password,
			noAuth:   service.Username == "" && service.Password == "",
		})
	}

	serviceWidth, urlWidth, userWidth := lipgloss.Width("Service"), lipgloss.Width("URL"), lipgloss.Width("Username")
	for _, row := range rows {
		serviceWidth = max(serviceWidth, lipgloss.Width(row.name))
		urlWidth = max(urlWidth, lipgloss.Width(row.url))
		userWidth = max(userWidth, lipgloss.Width(row.username))
	}
	serviceStyle := lipgloss.NewStyle().Width(serviceWidth + 3)
	urlStyleW := lipgloss.NewStyle().Width(urlWidth + 3)
	userStyle := lipgloss.NewStyle().Width(userWidth + 3)

	var s strings.Builder
	s.WriteString(tui.TitleStyle.Render("Access"))
	s.WriteString("\n")

	dim := lipgloss.NewStyle().Foreground(tui.MutedColor)
	s.WriteString("  ")
	s.WriteString(serviceStyle.Render(dim.Render("Service")))
	s.WriteString(urlStyleW.Render(dim.Render("URL")))
	s.WriteString(userStyle.Render(dim.Render("Username")))
	s.WriteString(dim.Render("Password / Auth"))
	s.WriteString("\n")

	for _, row := range rows {
		username := tui.DimStyle.Render("-")
		if row.username != "" {
			username = valueStyle.Render(row.username)
		}

		auth := tui.DimStyle.Render("-")
		switch {
		case row.noAuth:
			auth = tui.DimStyle.Render("no auth")
		case row.password != "":
			auth = secretStyle.Render(row.password)
		}

		s.WriteString("  ")
		s.WriteString(serviceStyle.Render(row.name))
		s.WriteString(urlStyleW.Render(linkURL(row.url)))
		s.WriteString(userStyle.Render(username))
		s.WriteString(auth)
		s.WriteString("\n")
	}

	switch {
	case m.loading:
		s.WriteString("  ")
		s.WriteString(helpStyle.Render("Scanning for further local services..."))
		s.WriteString("\n")
	case m.err != nil:
		s.WriteString("  ")
		s.WriteString(errorStyle.Render(m.err.Error()))
		s.WriteString("\n")
	}
	if m.username == "" && m.password == "" {
		s.WriteString("  ")
		s.WriteString(helpStyle.Render("Admin credentials will appear here once Shopware is installed."))
		s.WriteString("\n")
	}

	return s.String()
}

func (m OverviewModel) renderWatchers() string {
	var s strings.Builder
	s.WriteString(tui.TitleStyle.Render("Watchers"))
	s.WriteString("\n")
	s.WriteString(m.renderWatcherStatus("Admin", m.adminWatchRunning, m.adminWatchStarting, m.adminWatchReady, m.adminWatchFailure, m.adminWatchURL, m.cursor == 0))
	s.WriteString(m.renderWatcherStatus("Storefront", m.sfWatchRunning, m.sfWatchStarting, m.sfWatchReady, m.sfWatchFailure, m.sfWatchURL, m.cursor == 1))
	return s.String()
}

func (m OverviewModel) renderBackgroundProcesses() string {
	nameWidth := 0
	for _, proc := range m.background {
		nameWidth = max(nameWidth, lipgloss.Width(proc.Name))
	}
	nameStyle := lipgloss.NewStyle().Width(nameWidth + 3)

	var s strings.Builder
	for _, proc := range m.background {
		dot := tui.StateDot(tui.DotOK)
		status := lipgloss.NewStyle().Foreground(tui.SuccessColor).Render("running")
		if !proc.Running {
			dot = tui.StateDot(tui.DotPending)
			status = tui.DimStyle.Render("stopped")
		}
		fmt.Fprintf(&s, "  %s %s%s\n", dot, nameStyle.Render(proc.Name), status)
	}
	return s.String()
}

func (m OverviewModel) startAdminWatch() tea.Cmd {
	e := m.executor
	projectRoot := m.projectRoot
	shopCfg := m.shopCfg

	return startWatcher(watcherAdmin, m.ctx, m.adminWatchProxied(), func(ctx context.Context, out io.Writer) (*executor.Process, error) {
		logStep(out, "Preparing plugins.json...")
		if err := extension.WriteProjectPluginJson(ctx, projectRoot, shopCfg, e); err != nil {
			return nil, &extension.WatcherStepError{
				Step: extension.WatcherStepPluginsJSON,
				Err:  fmt.Errorf("preparing plugins.json: %w", err),
			}
		}

		watchProcess, err := extension.PrepareAdminWatcher(ctx, projectRoot, e, out)
		if err != nil {
			return nil, fmt.Errorf("starting admin watcher: %w", err)
		}

		return watchProcess, nil
	})
}

func (m OverviewModel) startStorefrontWatch(opts extension.StorefrontWatcherOptions) tea.Cmd {
	e := m.executor
	projectRoot := m.projectRoot
	shopCfg := m.shopCfg

	opts = storefrontWatchOptions(projectRoot, opts)

	return startWatcher(watcherStorefront, m.ctx, opts.ProxyHostname != "", func(ctx context.Context, out io.Writer) (*executor.Process, error) {
		opts.VitePublicPort = int(shopCfg.DockerPorts(dockerpkg.ServiceWeb)[dockerpkg.PortStorefrontVite])

		// When proxied, use the shared storefront-watch hostname. Do not start
		// with local-port settings if the registry cannot be read.
		host, err := proxy.RegisteredHostname(projectRoot)
		if err != nil {
			return nil, fmt.Errorf("cannot read the shared proxy registry: %w", err)
		}
		if host != "" {
			opts.ProxyHostname = "storefront-watch." + host
		}

		logStep(out, "Preparing plugins.json...")
		if err := extension.WriteProjectPluginJson(ctx, projectRoot, shopCfg, e); err != nil {
			return nil, &extension.WatcherStepError{
				Step: extension.WatcherStepPluginsJSON,
				Err:  fmt.Errorf("preparing plugins.json: %w", err),
			}
		}

		watchProcess, err := extension.PrepareStorefrontWatcher(ctx, projectRoot, e, opts, nil, out)
		if err != nil {
			return nil, fmt.Errorf("starting storefront watcher: %w", err)
		}

		return watchProcess, nil
	})
}

// adminWatchProxied is whether the admin watcher runs behind the shared proxy.
func (m OverviewModel) adminWatchProxied() bool {
	return m.env != nil && m.env.ProxyHost() != ""
}

// storefrontWatchOptions routes the storefront watcher through the shared proxy for registered projects, like the standalone command.
func storefrontWatchOptions(projectRoot string, opts extension.StorefrontWatcherOptions) extension.StorefrontWatcherOptions {
	if host := registeredHostname(projectRoot); host != "" {
		opts.ProxyHostname = "storefront-watch." + host
	}
	return opts
}

// logStep mirrors extension.logStep for prep work done inside the dev package itself.
func logStep(out io.Writer, msg string) {
	_, _ = fmt.Fprintf(out, "\n> %s\n", msg)
}

// startWatcher runs a watcher's preparation steps in the background, streaming
// all of their output (including npm install) into a line channel that is shown
// live in the Logs tab. The watcher process started by prepare is streamed into
// the same channel and stored on the returned handle so it can be stopped later.
//
// It returns a batch of two commands: one emits watcherStartedMsg immediately
// (so log streaming begins), and another emits watcherRunningMsg once the
// preparation goroutine signals that the dev-server process is starting (or
// preparation failed). This keeps the UI in a visible "starting" state during
// preparation rather than flipping to "running" instantly.
func startWatcher(name string, parent context.Context, proxied bool, prepare func(ctx context.Context, out io.Writer) (*executor.Process, error)) tea.Cmd {
	handle := &watcherHandle{}
	lines := make(chan string, tui.StreamBufferSize)
	running := make(chan error, 1) // buffered so the goroutine never blocks

	startedCmd := func() tea.Msg {
		go func() {
			defer close(lines)

			ctx := handle.begin(logging.DisableLogger(parent))
			pr, pw := io.Pipe()

			scanDone := make(chan struct{})
			go func() {
				defer close(scanDone)
				scanner := bufio.NewScanner(pr)
				scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
				for scanner.Scan() {
					lines <- scanner.Text()
				}
			}()

			process, err := prepare(ctx, pw)
			// Stop streaming the preparation output before handling the process so
			// the prep scanner drains and following process output stays ordered.
			_ = pw.Close()
			<-scanDone

			if err != nil {
				lines <- errorStyle.Render(err.Error())
				running <- err
				return
			}

			// If the user stopped the watcher while prepare was running, do not
			// keep the freshly started dev server around as an orphan. Cleanup
			// must still run when the command context is already cancelled.
			if handle.set(process) {
				stopCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
				_ = process.Stop(stopCtx)
				cancel()
				running <- errors.New("watcher stopped")
				return
			}

			lines <- helpStyle.Render("> Starting watcher...")
			running <- nil // signal: preparation succeeded, process is starting

			stdout, err := process.StartCombined()
			if err != nil {
				lines <- errorStyle.Render(err.Error())
				return
			}

			scanner := bufio.NewScanner(stdout)
			scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
			for scanner.Scan() {
				lines <- scanner.Text()
			}
			// Surface a non-zero exit (e.g. the dev server crashing on a busy
			// port) unless the user stopped the watcher, where the signal-induced
			// exit error is expected.
			if runErr := process.Wait(); runErr != nil && !handle.isStopped() {
				lines <- errorStyle.Render(runErr.Error())
			}
		}()

		return watcherStartedMsg{
			name:    name,
			handle:  handle,
			lines:   lines,
			proxied: proxied,
		}
	}

	runningCmd := func() tea.Msg {
		err := <-running
		return watcherRunningMsg{
			name: name,
			err:  err,
		}
	}

	return tea.Batch(startedCmd, runningCmd)
}

func (m OverviewModel) renderWatcherStatus(label string, running, starting, ready bool, failure, url string, focused bool) string {
	// A watcher that has started but is not yet answering (e.g. the webpack
	// storefront watcher during its first compile) stays in the "starting"
	// state, so its URL is not shown until clicking it actually works.
	serving := running && ready
	warming := starting || (running && !ready)
	failed := running && !ready && failure != ""

	var checkbox, status string
	switch {
	case failed:
		errorStyle := lipgloss.NewStyle().Foreground(tui.ErrorColor)
		checkbox = errorStyle.Render("[!]")
		status = errorStyle.Render("not responding") + "\n      " + tui.DimStyle.Render(failure)
	case serving:
		if focused {
			checkbox = lipgloss.NewStyle().Bold(true).Foreground(tui.BrandColor).Render("[x]")
		} else {
			checkbox = lipgloss.NewStyle().Render("[x]")
		}
		status = lipgloss.NewStyle().Bold(true).Render("running")
	case warming:
		checkbox = lipgloss.NewStyle().Foreground(tui.BrandColor).Render("[~]")
		status = lipgloss.NewStyle().Foreground(tui.BrandColor).Render("starting...")
	default:
		if focused {
			checkbox = lipgloss.NewStyle().Bold(true).Foreground(tui.BrandColor).Render("[ ]")
		} else {
			checkbox = tui.DimStyle.Render("[ ]")
		}
		status = tui.DimStyle.Render("stopped")
	}

	row := fmt.Sprintf("  %s %s%s\n", checkbox, lipgloss.NewStyle().Width(14).Render(label), status)
	if serving && url != "" {
		row += "      " + tui.StyledLink(url, watchLinkLabel(url)+" ↗", tui.LinkStyle) + "\n"
	}
	return row
}

// ResolveShopURL rewrites the port in shopURL to webPort, the host port the web
// container is actually published on. The configured URL is returned unchanged
// when shopURL is empty, webPort is 0, or shopURL cannot be parsed.
func ResolveShopURL(shopURL string, webPort int) string {
	if shopURL == "" || webPort == 0 {
		return shopURL
	}

	u, err := url.Parse(shopURL)
	if err != nil || u.Host == "" {
		return shopURL
	}

	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(webPort))
	return u.String()
}

func discoverServices(ctx context.Context, env *dockerpkg.Environment) tea.Cmd {
	return func() tea.Msg {
		if env == nil {
			return servicesLoadedMsg{}
		}
		running, err := env.Discover(ctx)
		return servicesLoadedMsg{
			services:   running.Services,
			background: running.Background,
			webPort:    running.WebPort,
			err:        err,
		}
	}
}

func loadShopwareVersion(projectRoot string) tea.Cmd {
	return func() tea.Msg {
		return shopwareVersionLoadedMsg{
			version: shop.DetectShopwareVersion(projectRoot),
		}
	}
}

// loadSecurityEnd fetches, for the running Shopware major.minor release, the
// date until which security updates are provided (the end-of-life date reported
// by endoflife.date). It resolves to an empty string when the version cannot be
// reduced to a major.minor cycle or the release is unknown to the API.
func loadSecurityEnd(parent context.Context, version string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, securityEndTimeout)
		defer cancel()
		return securityEndLoadedMsg{
			securityEnd: fetchSecurityEnd(ctx, version),
		}
	}
}

// securityEndTimeout bounds the endoflife.date lookup so a slow or unreachable
// API cannot leave the lookup hanging.
const securityEndTimeout = 5 * time.Second

func fetchSecurityEnd(ctx context.Context, version string) time.Time {
	release := majorMinor(version)
	if release == "" {
		return time.Time{}
	}

	resp, err := endoflife.NewClient().ProductRelease(ctx, "shopware", release)
	if err != nil || resp.Result.EolFrom == nil {
		return time.Time{}
	}
	return resp.Result.EolFrom.Time
}

// securityPluginTimeout bounds the console call and the Store lookup of the
// Security Plugin check so neither a stuck container nor an unreachable Store
// leaves the row loading forever.
const securityPluginTimeout = 15 * time.Second

// loadSecurityPlugin checks whether the Security Plugin is present, active and
// at the latest version compatible with the project's Shopware version.
func loadSecurityPlugin(parent context.Context, projectRoot, shopwareVersion string, exec executor.Executor) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, securityPluginTimeout)
		defer cancel()
		return securityPluginLoadedMsg{
			status: securityplugin.NewChecker(projectRoot, shopwareVersion, exec).Check(ctx),
		}
	}
}

// renderSecurityPlugin renders the Security Plugin row of the Shop section:
// red when the plugin is missing, yellow when it is inactive or outdated, green
// when it is active and current, and muted when that cannot be determined. A
// status that needs action is followed by the steps that resolve it.
func (m OverviewModel) renderSecurityPlugin() string {
	key := "Security Plugin"
	if m.securityPluginLoading {
		return tui.KVRow(key, helpStyle.Render("checking"))
	}

	var c color.Color
	switch m.securityPlugin.State {
	case securityplugin.StateMissing:
		c = tui.ErrorColor
	case securityplugin.StateInactive, securityplugin.StateOutdated:
		c = tui.WarnColor
	case securityplugin.StateUpToDate:
		c = tui.SuccessColor
	case securityplugin.StateUnknown:
		c = tui.MutedColor
	}

	var row strings.Builder
	row.WriteString(tui.KVRow(key, lipgloss.NewStyle().Foreground(c).Render(m.securityPlugin.Label())))
	for _, step := range m.securityPlugin.NextSteps() {
		// The docs URL is too long for the column, so it becomes a short link.
		text, linked := strings.CutSuffix(step, securityplugin.DocsURL)
		hint := helpStyle.Render(text)
		if linked {
			hint += tui.StyledLink(securityplugin.DocsURL, "the Security Plugin documentation", tui.LinkStyle)
		}
		row.WriteString(strings.Repeat(" ", tui.KVRowIndent) + hint + "\n")
	}
	return row.String()
}

// renderSecurityEnd formats the end-of-life date as "until YYYY-MM-DD (N days
// left)", colored by how much runway is left relative to now: green with more
// than a year, yellow within a year, and red within a month or already expired.
func renderSecurityEnd(eol, now time.Time) string {
	text := "until " + eol.Format("2006-01-02") + " (" + securityEndRemaining(eol, now) + ")"

	var c color.Color
	switch securityEndLevel(eol, now) {
	case securityEndCritical:
		c = tui.ErrorColor
	case securityEndWarning:
		c = tui.WarnColor
	case securityEndOK:
		c = tui.SuccessColor
	}

	return lipgloss.NewStyle().Foreground(c).Render(text)
}

// securityEndRemaining returns a human-readable description of the time left
// until eol, counted in whole days: "N days left", "1 day left", "expires
// today", or "expired" once the date has passed.
func securityEndRemaining(eol, now time.Time) string {
	remaining := eol.Sub(now)
	if remaining < 0 {
		return "expired"
	}
	days := int(remaining / (24 * time.Hour))
	switch days {
	case 0:
		return "expires today"
	case 1:
		return "1 day left"
	default:
		return fmt.Sprintf("%d days left", days)
	}
}

type securityEndStatus int

const (
	securityEndOK       securityEndStatus = iota // more than a year of support left
	securityEndWarning                           // less than a year left
	securityEndCritical                          // within a month or already expired
)

// securityEndLevel classifies how urgent the end of security support is: red
// within a month or expired, yellow within a year, green otherwise.
func securityEndLevel(eol, now time.Time) securityEndStatus {
	switch remaining := eol.Sub(now); {
	case remaining < 30*24*time.Hour:
		return securityEndCritical
	case remaining < 365*24*time.Hour:
		return securityEndWarning
	default:
		return securityEndOK
	}
}

// majorMinor reduces a full Shopware version like "6.7.0.0" to its major.minor
// release cycle ("6.7"), which is how endoflife.date identifies releases. It
// returns an empty string when the version does not have at least two segments.
func majorMinor(version string) string {
	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return ""
	}
	return parts[0] + "." + parts[1]
}
