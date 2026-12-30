package ssh

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/phar"
	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/testhelper"
)

// TestEmbeddedPHPSyntax verifies every embedded deployment PHP file parses cleanly.
func TestEmbeddedPHPSyntax(t *testing.T) {
	php := testhelper.RequireTool(t, "php")

	var checked int
	err := fs.WalkDir(deploymentPHP, "php", func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(file, ".php") {
			return err
		}
		checked++
		data, err := deploymentPHP.ReadFile(file)
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(t.Context(), php, "-l")
		cmd.Stdin = bytes.NewReader(data)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "syntax error in %s: %s", file, out)
		return nil
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, checked, 19)
}

// runPHPHarness executes a short PHP test script packaged together with the
// embedded deployment php/ library files and returns its stdout.
func runPHPHarness(t *testing.T, script string, input any) []byte {
	t.Helper()
	php := testhelper.RequireTool(t, "php")
	files := fstest.MapFS{
		"harness.php": {Data: []byte(script)},
	}
	err := fs.WalkDir(deploymentPHP, "php", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := deploymentPHP.ReadFile(name)
		if err != nil {
			return err
		}
		files[name] = &fstest.MapFile{Data: data}
		return nil
	})
	require.NoError(t, err)

	program, err := phar.Build(files, "harness.php")
	require.NoError(t, err)
	encoded, err := json.Marshal(input)
	require.NoError(t, err)

	cmd := exec.CommandContext(t.Context(), php, program.PHPArgs(string(encoded))...)
	cmd.Stdin = program.Stdin()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "%s", stderr.String())
	return out
}

// TestGoAndPHPLayoutContractParity ensures Go and PHP accept and reject the
// exact same deployment layout paths and reserved active symlink names.
func TestGoAndPHPLayoutContractParity(t *testing.T) {
	cases := []string{
		"/srv/shop/current",
		"/srv/shop/live",
		"/var/www/shop",
		"/srv/shop/live/",
		"/srv/shop/live's shop",
		"",
		".",
		"relative/live",
		"/",
		"/shop",
		"/srv/shop/releases",
		"/srv/shop/shared",
		"/srv/shop/runtime",
		"/srv/shop/.shopware-cli",
		"/srv/shop/.current-event",
		"/srv/shop/live\x00",
		"/srv/shop/live\n",
		"/srv/shop\\live",
	}

	type phpInput struct {
		Root    string `json:"root"`
		Current string `json:"current"`
	}
	payload := make([]phpInput, len(cases))
	for i, dir := range cases {
		cleaned := path.Clean(dir)
		payload[i] = phpInput{Root: path.Dir(cleaned), Current: path.Base(cleaned)}
		if dir == "" || !strings.HasPrefix(dir, "/") || strings.Contains(dir, "\\") || strings.ContainsFunc(dir, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			// Pass raw invalid directory details so PHP also exercises its own rejection rules.
			payload[i] = phpInput{Root: dir, Current: path.Base(cleaned)}
		}
	}

	out := runPHPHarness(t, `<?php
require __DIR__ . '/php/bootstrap.php';
$cases = json_decode($argv[1], true, 512, JSON_THROW_ON_ERROR);
$results = [];
foreach ($cases as $case) {
    try {
        $root = deploymentRoot($case);
        deploymentCurrentPath($case, $root);
        $results[] = true;
    } catch (Throwable) {
        $results[] = false;
    }
}
echo json_encode($results, JSON_THROW_ON_ERROR);
`, payload)

	var phpAllowed []bool
	require.NoError(t, json.Unmarshal(out, &phpAllowed))
	require.Len(t, phpAllowed, len(cases))
	for i, dir := range cases {
		_, goErr := (&SSH{directory: dir}).deploymentRoot()
		assert.Equal(t, goErr == nil, phpAllowed[i], "Go and PHP layout validation diverged for %q", dir)
	}
}

// TestGoAndPHPReleaseNameContractParity verifies Go and PHP accept the same release names.
func TestGoAndPHPReleaseNameContractParity(t *testing.T) {
	cases := []string{
		"release-1",
		"2026.12.21_rc1",
		"A",
		strings.Repeat("a", 128),
		strings.Repeat("a", 129),
		"",
		".",
		"..",
		".hidden",
		"-leading-dash",
		"_leading-underscore",
		"has space",
		"has/slash",
		"has\\backslash",
		"has\nnewline",
	}

	out := runPHPHarness(t, `<?php
require __DIR__ . '/php/bootstrap.php';
$cases = json_decode($argv[1], true, 512, JSON_THROW_ON_ERROR);
echo json_encode(array_map(static fn (string $name): bool => deploymentValidName($name), $cases), JSON_THROW_ON_ERROR);
`, cases)

	var phpValid []bool
	require.NoError(t, json.Unmarshal(out, &phpValid))
	require.Len(t, phpValid, len(cases))
	for i, name := range cases {
		assert.Equal(t, sshReleaseNamePattern.MatchString(name), phpValid[i], "Go and PHP release name validation diverged for %q", name)
	}
}

// TestGoAndPHPCachetoolContractParity verifies Go and PHP agree on CacheTool option validation.
func TestGoAndPHPCachetoolContractParity(t *testing.T) {
	root := t.TempDir()
	webPath := t.TempDir()
	configFile := filepath.Join(t.TempDir(), "cachetool.yml")
	testhelper.WriteFile(t, configFile, "adapter: fastcgi\n")

	cases := []struct {
		name string
		cfg  shop.EnvironmentSSHCachetoolConfig
	}{
		{"valid fcgi default", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "fcgi"}},
		{"valid fcgi socket", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "fcgi", FCGI: "/run/php/fpm.sock", FCGIChroot: "/srv/shop"}},
		{"valid web", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "web", WebURL: "https://shop.example.com/cachetool", WebPath: webPath}},
		{"valid config", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Config: configFile}},
		{"invalid adapter cli", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "cli"}},
		{"config with inline option", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Config: configFile, Adapter: "fcgi"}},
		{"fcgi with web url", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "fcgi", WebURL: "https://shop.example.com"}},
		{"web with fcgi", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "web", WebURL: "https://shop.example.com", WebPath: webPath, FCGI: "/run/php.sock"}},
		{"web missing path", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "web", WebURL: "https://shop.example.com"}},
		{"web invalid query url", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "web", WebURL: "https://shop.example.com?x=1", WebPath: webPath}},
		{"tmp dir traversal", shop.EnvironmentSSHCachetoolConfig{Enabled: new(true), Adapter: "fcgi", TmpDir: "/tmp/../etc"}},
	}

	type phpCase struct {
		Root    string            `json:"root"`
		Options sshCachetoolInput `json:"options"`
	}
	payload := make([]phpCase, len(cases))
	for i, tc := range cases {
		payload[i] = phpCase{
			Root: root,
			Options: sshCachetoolInput{
				EnvironmentSSHCachetoolConfig: tc.cfg,
				Version:                       cachetoolVersion,
				URL:                           cachetoolURL,
				SHA256:                        cachetoolSHA256,
				TimeoutSeconds:                30,
			},
		}
	}

	out := runPHPHarness(t, `<?php
require __DIR__ . '/php/bootstrap.php';
$cases = json_decode($argv[1], true, 512, JSON_THROW_ON_ERROR);
$results = [];
foreach ($cases as $case) {
    try {
        deploymentCachetoolValidateOptions($case['options']);
        deploymentCachetoolConfigure($case['options'], $case['root'], 'current');
        $results[] = true;
    } catch (Throwable) {
        $results[] = false;
    }
}
echo json_encode($results, JSON_THROW_ON_ERROR);
`, payload)

	var phpValid []bool
	require.NoError(t, json.Unmarshal(out, &phpValid))
	require.Len(t, phpValid, len(cases))
	for i, tc := range cases {
		assert.Equal(t, tc.cfg.Validate() == nil, phpValid[i], "Go and PHP CacheTool validation diverged for %s", tc.name)
	}
}

func TestDeploymentPHPProcessRestartHostMatching(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"de-nserver.de", true},
		{"web01.de-nserver.de", true},
		{"WEB01.DE-NSERVER.DE", true},
		{"not-de-nserver.de", false},
		{"de-nserver.de.example.com", false},
		{"shop.example.com", false},
	}
	hosts := make([]string, len(cases))
	for i, tc := range cases {
		hosts[i] = tc.host
	}
	out := runPHPHarness(t, `<?php
require __DIR__ . '/php/bootstrap.php';
$hosts = json_decode($argv[1], true, 512, JSON_THROW_ON_ERROR);
echo json_encode(array_map(static fn (string $h): bool => deploymentHostRequiresPHPProcessRestart($h), $hosts), JSON_THROW_ON_ERROR);
`, hosts)

	var got []bool
	require.NoError(t, json.Unmarshal(out, &got))
	require.Len(t, got, len(cases))
	for i, tc := range cases {
		assert.Equal(t, tc.want, got[i], "host %s", tc.host)
	}
}
