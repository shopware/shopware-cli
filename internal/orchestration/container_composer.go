package orchestration

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

const (
	composerDirectory = ".composer"
	composerAuthFile  = "auth.json"
)

// composerHome lies in the mounted home, so Composer keeps its cache between
// runs. Paths in the container are joined with path, because filepath would
// use the separator of the host.
var composerHome = path.Join(containerHome, composerDirectory)

// composerAuthEnv holds Composer credentials as JSON.
const composerAuthEnv = "COMPOSER_AUTH"

// composerCredentialsMount returns the read-only mount of the user's
// auth.json, and false when there is none. The home argument is the directory
// mounted as the container's home. The file is mounted because its content
// would be visible as a variable when someone inspects the container.
func composerCredentialsMount(home string) (runtime.ContainerMount, bool, error) {
	credentials := composerCredentialsFile()
	if credentials != "" {
		// A relative COMPOSER_HOME gives a relative path, and the engine only
		// mounts an absolute one.
		absolute, err := filepath.Abs(credentials)
		if err != nil {
			return runtime.ContainerMount{}, false, fmt.Errorf("cannot resolve Composer credentials: %w", err)
		}

		credentials, _ = filepath.EvalSymlinks(absolute)
	}

	if err := prepareCredentialsMountPoint(home, credentials != ""); err != nil {
		return runtime.ContainerMount{}, false, fmt.Errorf("cannot prepare mount point for Composer credentials: %w", err)
	}

	if credentials == "" {
		return runtime.ContainerMount{}, false, nil
	}

	return runtime.ContainerMount{Source: credentials, Target: path.Join(composerHome, composerAuthFile), ReadOnly: true}, true, nil
}

// prepareCredentialsMountPoint creates the empty file that auth.json is
// mounted onto, because the engine would create it as root. Without
// credentials it removes the file, because Composer fails on an empty
// auth.json.
//
// Commands in a container can write to the home. Whatever they left in place
// of Composer's home or the file is replaced, and os.Root refuses a symlink
// that points out of the home.
func prepareCredentialsMountPoint(home string, wanted bool) error {
	directory := composerDirectory
	mountPoint := filepath.Join(directory, composerAuthFile)

	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}

	defer func() { _ = root.Close() }()

	if info, err := root.Lstat(directory); err == nil && !info.IsDir() {
		if err := root.RemoveAll(directory); err != nil {
			return err
		}
	}

	if err := root.MkdirAll(directory, 0o700); err != nil {
		return err
	}

	info, err := root.Lstat(mountPoint)
	if err == nil && wanted && info.Mode().IsRegular() {
		return nil
	}

	if err := root.RemoveAll(mountPoint); err != nil || !wanted {
		return err
	}

	file, err := root.OpenFile(mountPoint, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		// A CLI that started at the same time may have created it.
		if info, statErr := root.Lstat(mountPoint); statErr == nil && info.Mode().IsRegular() {
			return nil
		}
	}

	if err != nil {
		return err
	}

	return file.Close()
}

// composerCredentialsFile returns the user's auth.json, or "". Like Composer
// it looks in COMPOSER_HOME when that is set, otherwise in the usual homes.
func composerCredentialsFile() string {
	homes := []string{os.Getenv("COMPOSER_HOME")}

	if homes[0] == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}

		homes = []string{
			filepath.Join(home, composerDirectory),
			filepath.Join(cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "composer"),
		}
	}

	for _, home := range homes {
		file := filepath.Join(home, composerAuthFile)
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
			return file
		}
	}

	return ""
}

// compactComposerAuth puts COMPOSER_AUTH on one line. It is JSON and often
// spans several lines, which a container cannot receive.
func compactComposerAuth(env map[string]string) {
	auth, ok := env[composerAuthEnv]
	if !ok {
		return
	}

	var compact bytes.Buffer
	if json.Compact(&compact, []byte(auth)) == nil {
		env[composerAuthEnv] = compact.String()
	}
}
