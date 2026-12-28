package proxy

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/shopware/shopware-cli/internal/system"
)

// CheckResult is the outcome of one verification step.
type CheckResult struct {
	// Name describes what was checked, e.g. "OS resolves *.shopware.local".
	Name string
	// Err is nil when the check passed.
	Err error
	// Hint tells the user how to fix a failed check.
	Hint string
	// Pending marks a failure that only means "this layer is not running yet":
	// its container does not exist or stopped cleanly. A restarting container,
	// an unreachable port or a wrong answer are real failures, never pending.
	Pending bool
}

// Verify runs the proxy health checks bottom-up and stops at the first
// failure, since later layers depend on earlier ones. It never mutates any
// state, so it is safe to run at any time.
func Verify(ctx context.Context, baseDomain string, checkTrust bool) []CheckResult {
	// The shared proxy needs the shared DNS container and OS resolver wiring,
	// neither of which is supported natively on Windows; running the checks there
	// only produces a misleading "run setup" timeout, so stop with a clear result.
	if runtime.GOOS == "windows" {
		return []CheckResult{{
			Name: "Proxy is supported on macOS and Linux",
			Err:  errors.New("the shared proxy is not supported natively on Windows"),
			Hint: "Run shopware-cli inside WSL2 to use the proxy (see docs/proxy.md).",
		}}
	}

	return runChecks(ctx, verifyChecks(ctx, baseDomain, checkTrust))
}

// verifyChecks lists the layers of the proxy chain in dependency order.
// checkTrust adds the HTTPS check, which only passes with a trusted CA.
func verifyChecks(ctx context.Context, baseDomain string, checkTrust bool) []verifyCheck {
	probe := randomProbeHostname(baseDomain)

	checks := []verifyCheck{
		{
			name: "Docker is running",
			run:  checkDocker,
			hint: "Start Docker and run \"shopware-cli project proxy verify\" again",
		},
		{
			name: "DNS server answers *." + baseDomain,
			run: func(ctx context.Context) error {
				return checkDNSContainer(ctx, probe)
			},
			hint:     "Check \"docker logs " + DNSContainerName + "\", then run \"shopware-cli project proxy setup\" to recreate it",
			idleHint: "Run \"shopware-cli project proxy setup\" (or \"proxy up\" in a shop) to start it",
			idle:     dnsIdle,
		},
		{
			name: fmt.Sprintf("OS resolves *.%s to 127.0.0.1", baseDomain),
			run: func(ctx context.Context) error {
				return checkOSResolution(ctx, probe)
			},
			hint: osResolutionHint(baseDomain, SupportsWildcardDNS(ctx)),
		},
		{
			name:     "Shared proxy is running on port 443",
			run:      checkTraefik,
			hint:     "Check \"docker logs " + ContainerName + "\"; another local web server may also occupy port 80/443",
			idleHint: "Run \"shopware-cli project proxy up\" in a shop to start it",
			idle:     func(ctx context.Context, _ error) bool { return containerIdle(ctx, ContainerName) },
		},
	}

	if checkTrust {
		checks = append(checks, verifyCheck{
			name: fmt.Sprintf("HTTPS works and is trusted (https://%s/ping)", PingHostname(baseDomain)),
			run: func(ctx context.Context) error {
				return checkHTTPS(ctx, PingHostname(baseDomain))
			},
			hint: "Run \"shopware-cli project proxy setup\" so browsers trust the local HTTPS certificates (if sudo is blocked, it prints what to ask your IT team; Firefox needs certutil: " + certutilInstallHint() + ")",
		})
	}

	return checks
}

// verifyCheck is one layer of the proxy chain. idle, when set, decides whether
// the failure only means "not running yet"; idleHint then replaces hint.
type verifyCheck struct {
	name     string
	run      func(context.Context) error
	hint     string
	idleHint string
	idle     func(context.Context, error) bool
}

// runChecks runs the checks in order and stops at the first failure.
func runChecks(ctx context.Context, checks []verifyCheck) []CheckResult {
	var results []CheckResult
	for _, check := range checks {
		err := check.run(ctx)

		result := CheckResult{
			Name: check.name,
			Err:  err,
		}
		if err != nil {
			result.Hint = check.hint
			result.Pending = check.idle != nil && check.idle(ctx, err)
			if result.Pending && check.idleHint != "" {
				result.Hint = check.idleHint
			}
		}

		results = append(results, result)

		if err != nil {
			break
		}
	}

	return results
}

// osResolutionHint lists the likely causes when the DNS server answers but
// the operating system does not route queries to it. On macOS with a .local
// domain it additionally points at the mDNS/Bonjour conflict, since Apple
// treats that TLD specially. On systems without wildcard support it explains
// why and shows the manual /etc/hosts last resort instead.
func osResolutionHint(baseDomain string, wildcardSupported bool) string {
	if !wildcardSupported {
		return "This check can never pass here. " + NoSystemdResolvedGuidance(baseDomain)
	}

	// On WSL systemd-resolved answers, but getent bypasses it — a distinct,
	// known cause with its own fix, so the generic VPN/setup list would mislead.
	if system.IsWSL() {
		return WSLResolverGuidance()
	}

	lines := []string{
		"The DNS server works, but your system is not asking it. Likely causes:",
		"1. The one-time setup was never done on this machine",
		"   → run \"shopware-cli project proxy setup\" (needs sudo once)",
		"2. A VPN or a corporate security tool is taking over DNS on your machine",
		"   → disconnect the VPN and run \"shopware-cli project proxy verify\" again;",
		"     if it works then, ask your IT team to allow local DNS rules",
	}

	if runtime.GOOS == "darwin" && strings.HasSuffix(baseDomain, ".local") {
		alternative := strings.TrimSuffix(baseDomain, ".local") + ".internal"
		lines = append(lines,
			"3. macOS treats \".local\" names specially (Bonjour), which can conflict",
			"   → try a domain outside .local: \"shopware-cli project proxy setup --domain "+alternative+"\"",
		)
	}

	return strings.Join(lines, "\n")
}

// WSLResolverGuidance explains why OS resolution fails under WSL even though
// systemd-resolved answers — getent does not consult resolved — and how to fix
// it: add resolved to nsswitch as a fallback *after* dns. It must be last,
// because on WSL resolved only knows the proxy domain (no internet upstream), so
// putting it first would break internet DNS.
// libnss-resolve puts itself before dns on install, so the sed moves it to
// the end of the hosts line and keeps the other sources.
func WSLResolverGuidance() string {
	return strings.Join([]string{
		"Running under WSL: systemd-resolved answers, but getent (what this check and",
		"browsers use) does not ask it. Add resolved as a fallback in nsswitch — after",
		"\"dns\", never before it, so internet DNS keeps using the Windows gateway:",
		"",
		"  sudo apt-get install -y libnss-resolve",
		"  sudo sed -i -E '/^hosts:/{s/[[:space:]]+resolve([[:space:]]*\\[[^]]*\\])?//;s/[[:space:]]*$/ resolve/}' /etc/nsswitch.conf",
		"",
		"Then run \"shopware-cli project proxy verify\" again. Verify internet still",
		"resolves with: getent hosts one.one.one.one",
	}, "\n")
}

// randomProbeHostname returns a hostname under baseDomain that no cache has
// seen yet, so resolution checks prove live behavior.
func randomProbeHostname(baseDomain string) string {
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)

	return fmt.Sprintf("verify-%s.%s", hex.EncodeToString(buf), baseDomain)
}

func checkDocker(ctx context.Context) error {
	_, err := runDocker(ctx, "version", "--format", "{{.Server.Version}}")
	return err
}

// errWrongAnswer means something else answers on the DNS port, so the layer is never idle.
var errWrongAnswer = errors.New("the DNS server answered without an A record for 127.0.0.1")

// dnsIdle reports whether a failed DNS check only means the container is not running.
func dnsIdle(ctx context.Context, err error) bool {
	return !errors.Is(err, errWrongAnswer) && containerIdle(ctx, DNSContainerName)
}

// checkDNSContainer queries the shared DNS container directly, bypassing the
// OS resolver, to isolate DNS problems from resolver-configuration problems.
func checkDNSContainer(ctx context.Context, probe string) error {
	resp, err := queryDNS(ctx, fmt.Sprintf("127.0.0.1:%d", DNSPort), probe, dnsmessage.TypeA, 2*time.Second)
	if err != nil {
		if containerCrashLooping(ctx, DNSContainerName) {
			return errors.New("cannot reach the DNS server, its container keeps restarting")
		}
		return fmt.Errorf("the DNS server on 127.0.0.1:%d did not answer: %w", DNSPort, err)
	}

	for _, answer := range resp.Answers {
		if a, ok := answer.Body.(*dnsmessage.AResource); ok && a.A == [4]byte{127, 0, 0, 1} {
			return nil
		}
	}

	return fmt.Errorf("%w (asked for %s)", errWrongAnswer, probe)
}

// checkOSResolution resolves the probe through the operating system's own
// resolution path (not Go's resolver, which bypasses /etc/resolver and
// split-DNS configuration). It retries briefly because freshly written
// resolver configuration can take a moment to become effective.
func checkOSResolution(ctx context.Context, probe string) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = resolveViaOS(ctx, probe); err == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}

	return err
}

// HostnameResolves reports whether the system resolver answers hostname with 127.0.0.1.
func HostnameResolves(ctx context.Context, hostname string) bool {
	return resolveViaOS(ctx, hostname) == nil
}

func checkTraefik(ctx context.Context) error {
	if !ContainerIsRunning(ctx) {
		if containerCrashLooping(ctx, ContainerName) {
			return errors.New("cannot reach the shared proxy, its container keeps restarting")
		}
		return errors.New("the shared proxy container is not running")
	}

	conn, err := (&net.Dialer{
		Timeout: 2 * time.Second,
	}).DialContext(ctx, "tcp", "127.0.0.1:443")
	if err != nil {
		return fmt.Errorf("port 443 is not reachable: %w", err)
	}
	_ = conn.Close()

	return nil
}

// checkHTTPS proves the last mile: a TLS request to Traefik's ping endpoint
// validated against the system trust store — exactly what a browser does.
// The connection dials 127.0.0.1 directly since DNS correctness is already
// covered by checkOSResolution. A freshly started Traefik container accepts
// TCP (Docker publishes the port immediately) but drops requests for a few
// seconds until its config is loaded, so transient failures are retried;
// certificate errors are permanent and fail immediately.
func checkHTTPS(ctx context.Context, pingHostname string) error {
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{
					Timeout: 2 * time.Second,
				}).DialContext(ctx, network, "127.0.0.1:443")
			},
		},
	}

	deadline := time.Now().Add(8 * time.Second)

	for {
		err := pingOnce(ctx, client, pingHostname)
		if err == nil {
			return nil
		}

		// Certificate errors can be transient too: a restarting Traefik
		// briefly serves its self-signed default certificate until the
		// dynamic configuration is applied. Only a failure that persists
		// past the deadline is reported, classified for the right hint.
		if time.Now().After(deadline) {
			var certErr *tls.CertificateVerificationError
			if errors.As(err, &certErr) || strings.Contains(err.Error(), "certificate") {
				return fmt.Errorf("the certificate is not trusted: %w", err)
			}

			return err
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func pingOnce(ctx context.Context, client *http.Client, pingHostname string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://%s/ping", pingHostname), nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("https://%s/ping answered status %d instead of 200", pingHostname, resp.StatusCode)
	}

	return nil
}
