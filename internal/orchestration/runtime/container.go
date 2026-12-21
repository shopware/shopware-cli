package runtime

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// ContainerLabelRole names what the CLI created a container for. It
	// shares its namespace with the labels of the CLI's other containers.
	ContainerLabelRole = "com.shopware-cli.role"
	// ContainerRoleCommand marks a container that exists only to run commands.
	// A container runtime removes stopped ones that a killed CLI left behind.
	// Containers that are meant to stay never carry it.
	ContainerRoleCommand = "command"
)

// MountType selects where a container mount comes from.
type MountType string

const (
	// MountBind mounts a host path. It is also the default.
	MountBind MountType = "bind"
	// MountVolume mounts a named volume that the engine manages. The engine
	// creates a volume that does not exist yet.
	MountVolume MountType = "volume"
)

// ContainerMount makes a host path or a named volume available in a container.
type ContainerMount struct {
	// Type is the kind of the mount. Empty means MountBind.
	Type MountType
	// Source is an absolute host path or the name of a volume.
	Source string
	// Target is an absolute path inside the container.
	Target string
	// ReadOnly prevents writes to the mounted path.
	ReadOnly bool
}

// ContainerOptions describes the disposable containers a container runtime
// creates for its commands, independent of the engine.
type ContainerOptions struct {
	// Image is the image every command's container is created from.
	Image string
	// Entrypoint is started in place of the image's entrypoint and gets the
	// command as its arguments. Empty keeps the image's entrypoint, which
	// gets the command as its arguments.
	Entrypoint []string
	// Mounts are made available in every command's container.
	Mounts []ContainerMount
	// Env is set for every command. A command's own value wins. Every
	// variable must pass CheckContainerEnv.
	Env map[string]string
	// User runs the command as this user, as "uid:gid" or a name. Empty keeps
	// the image's user.
	User string
}

// CreateContainerOptions describes a container to create.
type CreateContainerOptions struct {
	// Image is the image the container is created from.
	Image string
	// Entrypoint replaces the image's entrypoint when set.
	Entrypoint string
	// Args are the arguments to the selected entrypoint.
	Args []string
	// Dir is the working directory inside the container.
	Dir string
	// User runs the container as this user. Empty keeps the image's user.
	User string
	// Env overrides environment values of the image.
	Env map[string]string
	// Mounts are host paths and named volumes available in the container.
	Mounts []ContainerMount
	// Labels are ownership and configuration metadata.
	Labels map[string]string
}

// containerEnvLimit is the size of a name and its value at which engine
// clients stop reading a variable.
const containerEnvLimit = 64 * 1024

// byteOrderMark starts a name that engine clients would read differently,
// because they strip the mark from the first line they read.
const byteOrderMark = "\ufeff"

// CheckContainerEnv reports why a variable cannot be passed to a container,
// or nil. Container runtimes hand variables to the engine line by line and
// without quoting. The error never contains the value, because values can be
// credentials.
func CheckContainerEnv(name, value string) error {
	switch {
	case name == "" || strings.ContainsAny(name, "=\x00") || strings.ContainsFunc(name, unicode.IsSpace) ||
		strings.HasPrefix(name, "#") || strings.HasPrefix(name, byteOrderMark) || !utf8.ValidString(name):
		return errors.New("invalid name")
	case strings.ContainsAny(value, "\r\n"):
		return errors.New("line breaks are not supported")
	case strings.Contains(value, "\x00") || !utf8.ValidString(value):
		return errors.New("the value is not valid text")
	case len(name)+len("=")+len(value) >= containerEnvLimit:
		return fmt.Errorf("it exceeds the limit of %d bytes", containerEnvLimit)
	default:
		return nil
	}
}
