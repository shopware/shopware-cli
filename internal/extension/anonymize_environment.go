package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/logging"
)

// projectFilesPHP prints, as JSON, the files of the project in the working
// directory that FindExtensionsFromProject reads: composer.lock and, for every
// candidate extension folder, its composer.json, manifest.xml, plugin.xml and
// extension config. Folders are listed separately because an existing folder
// without these files must still be mirrored, and so is a directory where one
// of these files belongs, so discovery decides about it as in the local scan.
// File contents are base64 encoded so any byte survives JSON. A folder or file
// that cannot be read, including one inside a folder that cannot be searched,
// stops the script with exit code 1, so the rules of an extension are never
// skipped silently.
//
// It is sent on stdin rather than as an argument, so it does not pass through
// the quoting of a remote login shell such as csh, which rejects its newlines
// and expands "!".
//
// Keep it in sync with FindExtensionsFromProject and ConfigLocations;
// TestCollectAnonymizationWithPHPMatchesLocalScan covers this.
const projectFilesPHP = `<?php
$dirs = [];
$files = [];
$fail = function (string $message) { fwrite(STDERR, $message . "\n"); exit(1); };
$exists = function (string $path) use (&$exists, $fail): bool {
	if (file_exists($path)) { return true; }
	$parent = dirname($path);
	if ($parent === '.' || !$exists($parent)) { return false; }
	if (is_dir($parent) && !is_executable($parent)) { $fail('cannot read ' . $parent); }
	return false;
};
$read = function (string $file) use (&$files, &$dirs, $exists, $fail) {
	if (!$exists($file)) { return; }
	if (is_dir($file)) { $dirs[] = $file; return; }
	if (!is_file($file)) { $fail('cannot read ' . $file . ': not a file or directory'); }
	$content = file_get_contents($file);
	if ($content === false) { $fail('cannot read ' . $file); }
	$files[$file] = base64_encode($content);
};
$folder = function (string $dir) use (&$dirs, $read) {
	$dirs[] = $dir;
	foreach (['composer.json', 'manifest.xml', 'plugin.xml', '.config/shopware-extension.yml', '.shopware-extension.yml', '.shopware-extension.yaml'] as $name) { $read($dir . '/' . $name); }
};
$read('composer.lock');
if (isset($files['composer.lock'])) {
	$lock = json_decode(base64_decode($files['composer.lock']), true);
	foreach (is_array($lock) && is_array($lock['packages'] ?? null) ? $lock['packages'] : [] as $package) {
		if (!is_array($package) || !is_string($package['name'] ?? null)) { continue; }
		if (!in_array($package['type'] ?? null, ['shopware-platform-plugin', 'shopware-bundle', 'shopware-app'], true)) { continue; }
		if ($exists('vendor/' . $package['name'])) { $folder('vendor/' . $package['name']); }
	}
}
foreach (['custom/static-plugins', 'custom/plugins', 'custom/apps'] as $base) {
	if (!$exists($base)) { continue; }
	$entries = scandir($base);
	if ($entries === false) { $fail('cannot read ' . $base); }
	foreach ($entries as $entry) {
		if ($entry !== '.' && $entry !== '..' && $exists($base . '/' . $entry) && is_dir($base . '/' . $entry)) { $folder($base . '/' . $entry); }
	}
}
echo json_encode(['dirs' => $dirs, 'files' => (object) $files], JSON_THROW_ON_ERROR | JSON_UNESCAPED_SLASHES);`

// projectFiles is the output of projectFilesPHP. Paths are relative to the
// project root and use forward slashes.
type projectFiles struct {
	Dirs  []string          `json:"dirs"`
	Files map[string][]byte `json:"files"`
}

// CollectAnonymizationFromEnvironment collects the anonymize rules of the
// extensions in the project of the given environment. Environments that run
// on the files of the local project root (local, Symfony CLI and Docker with
// its bind mount) are scanned directly. Any other environment, such as SSH,
// has its own files, which are read through PHP in that environment, so the
// local checkout plays no part.
func CollectAnonymizationFromEnvironment(ctx context.Context, environment executor.Executor, projectRoot string) (AnonymizationRules, error) {
	switch environment.Type() {
	case executor.TypeLocal, executor.TypeSymfonyCLI, executor.TypeDocker:
		logging.FromContext(ctx).Infof("Reading extension anonymization rules from %s", projectRoot)

		return CollectAnonymization(ctx, projectRoot)
	default:
		root := environment.NormalizePath(projectRoot)
		logging.FromContext(ctx).Infof("Reading extension anonymization rules from %s in the %s environment", root, environment.Type())

		return collectAnonymizationWithPHP(ctx, environment, root)
	}
}

// collectAnonymizationWithPHP mirrors the files FindExtensionsFromProject reads
// from the environment's project root into a temporary directory and collects
// the rules there. Paths of the temporary directory in log messages and errors
// are replaced with root, the project root in the environment.
func collectAnonymizationWithPHP(ctx context.Context, environment executor.Executor, root string) (AnonymizationRules, error) {
	process := environment.PHPCommand(ctx, "-d", "display_errors=stderr")
	process.Cmd.Stdin = strings.NewReader(projectFilesPHP)

	out, err := process.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}

		return AnonymizationRules{}, fmt.Errorf("cannot read extensions in %s: %w", root, err)
	}

	var files projectFiles
	if err := json.Unmarshal(out, &files); err != nil {
		return AnonymizationRules{}, fmt.Errorf("cannot read extensions in %s: unexpected output: %w", root, err)
	}

	mirror, err := os.MkdirTemp("", "shopware-cli-anonymize-")
	if err != nil {
		return AnonymizationRules{}, fmt.Errorf("cannot create temporary directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(mirror) }()

	// Discovery resolves symlinks, e.g. /var to /private/var on macOS, so the
	// resolved path is the one to replace in messages.
	if mirror, err = filepath.EvalSymlinks(mirror); err != nil {
		return AnonymizationRules{}, fmt.Errorf("cannot resolve temporary directory: %w", err)
	}

	if err := writeProjectFiles(mirror, files); err != nil {
		return AnonymizationRules{}, fmt.Errorf("cannot mirror extensions in %s: %w", root, err)
	}

	paths := strings.NewReplacer(mirror, root)
	logger := logging.FromContext(ctx).Desugar().WithOptions(zap.WrapCore(func(core zapcore.Core) zapcore.Core {
		return relocatingCore{Core: core, paths: paths}
	}))

	rules, err := CollectAnonymization(logging.WithLogger(ctx, logger.Sugar()), mirror)
	if err != nil {
		return AnonymizationRules{}, &relocatedError{message: paths.Replace(err.Error()), err: err}
	}

	return rules, nil
}

// writeProjectFiles writes files below dir. os.Root rejects paths that would
// leave dir, so the environment cannot write elsewhere on this machine.
func writeProjectFiles(dir string, files projectFiles) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	for _, d := range files.Dirs {
		if err := root.MkdirAll(filepath.FromSlash(d), 0o755); err != nil {
			return err
		}
	}

	for name, content := range files.Files {
		if err := root.MkdirAll(filepath.FromSlash(path.Dir(name)), 0o755); err != nil {
			return err
		}

		if err := root.WriteFile(filepath.FromSlash(name), content, 0o644); err != nil {
			return err
		}
	}

	return nil
}

// relocatingCore replaces paths in log messages.
type relocatingCore struct {
	zapcore.Core
	paths *strings.Replacer
}

func (c relocatingCore) With(fields []zapcore.Field) zapcore.Core {
	return relocatingCore{Core: c.Core.With(fields), paths: c.paths}
}

func (c relocatingCore) Check(entry zapcore.Entry, checked *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(entry.Level) {
		return checked.AddCore(entry, c)
	}

	return checked
}

func (c relocatingCore) Write(entry zapcore.Entry, fields []zapcore.Field) error {
	entry.Message = c.paths.Replace(entry.Message)

	return c.Core.Write(entry, fields)
}

// relocatedError replaces paths in the message of err but keeps it in the chain.
type relocatedError struct {
	message string
	err     error
}

func (e *relocatedError) Error() string {
	return e.message
}

func (e *relocatedError) Unwrap() error {
	return e.err
}
