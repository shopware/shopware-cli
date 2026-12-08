package projectarchive

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/shopware/shopware-cli/logging"
)

// localAdapter is the only Flysystem adapter supported so far.
const localAdapter = "local"

const shopwareVersionParameter = "kernel.shopware_version"

// fileComponent describes how a Shopware filesystem is stored in an archive.
type fileComponent struct {
	name  string
	entry string
	// dirs are the directories below the filesystem root that belong to an
	// archive.
	dirs []string
	// public distinguishes the public from the private filesystem.
	public bool
}

// The public filesystem, of which only media and thumbnails belong to an
// archive, and the whole private filesystem.
var (
	publicFiles    = fileComponent{name: "public", entry: publicFilesEntry, dirs: []string{"media", "thumbnail"}, public: true}
	privateFiles   = fileComponent{name: "private", entry: privateFilesEntry, dirs: []string{"."}}
	fileComponents = []fileComponent{publicFiles, privateFiles}
)

// selected reports whether components include the file component.
func (c fileComponent) selected(components Components) bool {
	if c.public {
		return components.PublicFiles
	}

	return components.PrivateFiles
}

// packScript writes a tar of directories below the root ($1) to stdout.
// Symlinks are followed, as SSH deployments link shared directories into each
// release. Missing directories are skipped instead of created, as the source
// may be read-only, so an unused filesystem exports as an empty tar: two zero
// blocks, as BusyBox tar refuses to create an empty archive. Compression
// happens in Go: tar implementations disagree on padding compressed streams,
// which GNU tar rejects. COPYFILE_DISABLE stops macOS tar from adding
// AppleDouble "._" files for extended attributes, which other tars extract as
// regular files. bsdtar, the tar of macOS, also stores extended attributes like
// com.apple.provenance, ACLs and file flags as pax headers, which other tars
// warn about on every file; the --no-* options leave them out.
//
// A running shop keeps adding, writing, and deleting files while they are
// archived. GNU tar reports this with exit code 1 but still writes a valid
// archive, so it counts as success and tar's messages become a warning. Other
// tars do not detect it, or use exit code 1 for real errors and broken archives.
const packScript = `set -e
root=$1
shift
for dir do
	shift
	if [ -e "$root/$dir" ]; then set -- "$@" "$dir"; fi
done
[ $# -gt 0 ] || exec dd if=/dev/zero bs=1024 count=1 2>/dev/null
version=$(tar --version 2>/dev/null) || true
metadata=
case $version in *bsdtar*) metadata="--no-xattrs --no-acls --no-fflags" ;; esac
status=0
COPYFILE_DISABLE=1 tar -chf - $metadata -C "$root" "$@" || status=$?
case $version in *'GNU tar'*) [ "$status" -eq 1 ] && exit 0 ;; esac
exit "$status"`

// filesystemConfig is a Shopware filesystem configured in shopware.filesystem.
type filesystemConfig struct {
	Type   string `json:"type"`
	Config struct {
		Root string `json:"root"`
	} `json:"config"`
}

// filesystemsConfig are the public and private Shopware filesystems of a
// project.
type filesystemsConfig struct {
	Public  filesystemConfig `json:"public"`
	Private filesystemConfig `json:"private"`
}

// FileRoots are the local roots of the Shopware filesystems an export reads
// or an import writes. Only ResolveFileRoots creates them, so every root is
// known to be usable.
type FileRoots struct {
	// public and private are empty when the component is not needed.
	public, private string
}

// root returns the root of the component's filesystem.
func (r FileRoots) root(fc fileComponent) (string, error) {
	root := r.private
	if fc.public {
		root = r.public
	}
	if root == "" {
		return "", fmt.Errorf("cannot transfer %s files: the filesystem was not resolved", fc.name)
	}

	return root, nil
}

// ResolveFileRoots reads the resolved shopware.filesystem configuration of the
// project and returns the roots of the needed file components. It rejects
// filesystems an archive cannot be transferred to or from, so this happens
// before any data is read or written. The --format option of debug:config
// requires Symfony 6.3, shipped since Shopware 6.5.2.0.
func ResolveFileRoots(ctx context.Context, env Environment, needed Components) (FileRoots, error) {
	if !needed.PublicFiles && !needed.PrivateFiles {
		return FileRoots{}, nil
	}

	output, err := env.ConsoleCommand(ctx, "debug:config", "shopware", "filesystem", "--resolve-env", "--format=json", "--no-ansi").Output()
	if err != nil {
		return FileRoots{}, fmt.Errorf("cannot read the filesystem configuration: %w", commandError(err))
	}

	return parseFileRoots(output, needed)
}

func parseFileRoots(output []byte, needed Components) (FileRoots, error) {
	var filesystems filesystemsConfig
	if err := unmarshalConsoleJSON(output, &filesystems); err != nil {
		return FileRoots{}, fmt.Errorf("cannot parse the filesystem configuration: %w", err)
	}

	var roots FileRoots
	var err error
	if needed.PublicFiles {
		if roots.public, err = publicFiles.localRoot(filesystems.Public); err != nil {
			return FileRoots{}, err
		}
	}
	if needed.PrivateFiles {
		if roots.private, err = privateFiles.localRoot(filesystems.Private); err != nil {
			return FileRoots{}, err
		}
	}

	return roots, nil
}

// localRoot returns the root of the component's local filesystem and rejects
// other adapters. A root with an unresolved parameter like %env(...)% is
// rejected, as files would be read from or written to a literal directory of
// that name.
func (c fileComponent) localRoot(filesystem filesystemConfig) (string, error) {
	root := filesystem.Config.Root
	if !strings.EqualFold(filesystem.Type, localAdapter) {
		return "", fmt.Errorf("cannot transfer files of the %s filesystem: adapter %q is not supported, only %q", c.name, filesystem.Type, localAdapter)
	}
	if root == "" || root == "/" {
		return "", fmt.Errorf("cannot transfer files of the %s filesystem: invalid root %q", c.name, root)
	}
	if strings.Contains(root, "%") {
		return "", fmt.Errorf("cannot transfer files of the %s filesystem: root %q contains an unresolved parameter", c.name, root)
	}

	return root, nil
}

// ShopwareVersion returns the version of the Shopware project.
func ShopwareVersion(ctx context.Context, env Environment) (string, error) {
	output, err := env.ConsoleCommand(ctx, "debug:container", "--parameter="+shopwareVersionParameter, "--format=json", "--no-ansi").Output()
	if err != nil {
		return "", fmt.Errorf("cannot detect the Shopware version: %w", commandError(err))
	}

	return parseShopwareVersion(output)
}

func parseShopwareVersion(output []byte) (string, error) {
	var parameters map[string]string
	if err := unmarshalConsoleJSON(output, &parameters); err != nil {
		return "", fmt.Errorf("cannot detect the Shopware version: %w", err)
	}

	version := parameters[shopwareVersionParameter]
	if version == "" {
		return "", errors.New("cannot detect the Shopware version: parameter " + shopwareVersionParameter + " is empty")
	}

	return version, nil
}

// unmarshalConsoleJSON decodes the JSON object printed by a console command.
// Notices may surround it and contain braces themselves, like "{closure}", so
// the object starts with the first line that starts with a brace.
func unmarshalConsoleJSON(output []byte, v any) error {
	if !bytes.HasPrefix(output, []byte("{")) {
		if start := bytes.Index(output, []byte("\n{")); start >= 0 {
			output = output[start+1:]
		}
	}

	return json.NewDecoder(bytes.NewReader(output)).Decode(v)
}

// packFiles writes a tar.gz of the directories below root to w.
func packFiles(ctx context.Context, env Environment, root string, dirs []string, w io.Writer) error {
	gz := gzip.NewWriter(w)
	messages, err := runScript(ctx, env, packScript, append([]string{root}, dirs...), nil, gz)
	if err != nil {
		return err
	}

	if messages = strings.TrimSpace(messages); messages != "" {
		logger := logging.FromContext(ctx)
		logger.Warnf("Files in %s changed during the export, which is expected while the shop is running. "+
			"This is usually fine: new files are not referenced by the database, as it is exported first. "+
			"Only files deleted or overwritten during the export may be missing or incomplete in the archive. "+
			"Use \"--verbose\" to see the %d messages from tar", root, strings.Count(messages, "\n")+1)
		logger.Debugf("Messages from tar:\n%s", messages)
	}

	return gz.Close()
}

// runScript runs a shell script with args in the environment and returns what
// it wrote to stderr, which a failure carries in its error instead.
func runScript(ctx context.Context, env Environment, script string, args []string, stdin io.Reader, stdout io.Writer) (string, error) {
	process := env.Command(ctx, "sh", append([]string{"-c", script, "sh"}, args...)...)
	var stderr bytes.Buffer
	process.Cmd.Stdin = stdin
	process.Cmd.Stdout = stdout
	process.Cmd.Stderr = &stderr

	if err := process.Run(); err != nil {
		return "", withStderr(err, stderr.String())
	}

	return stderr.String(), nil
}

// commandError adds the captured stderr of a failed command to its error.
func commandError(err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return withStderr(err, string(exitErr.Stderr))
	}

	return err
}

func withStderr(err error, stderr string) error {
	if stderr = strings.TrimSpace(stderr); stderr != "" {
		return fmt.Errorf("%w: %s", err, stderr)
	}

	return err
}
