package runtime

const (
	// ContainerLabelRole names what the CLI created a container for. It
	// shares its namespace with the labels of the CLI's other containers.
	ContainerLabelRole = "com.shopware-cli.role"
	// ContainerRoleCommand marks a container that serves the commands of one
	// CLI run. A container runtime removes stopped ones that a killed CLI left behind.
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
