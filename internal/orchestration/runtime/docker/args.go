package docker

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"slices"
	"strings"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// createArgs returns the client arguments that create the container under
// name. With withEnv the client reads an env file from its input.
func createArgs(name string, options runtime.CreateContainerOptions, withEnv, interactive bool) []string {
	// --init forwards signals, so a command without its own handlers ends on
	// Stop. no-new-privileges keeps a command from gaining privileges through
	// setuid programs of the image.
	args := []string{"create", "--pull", "never", "--init", "--security-opt", "no-new-privileges"}
	if interactive {
		args = append(args, "--interactive")
	}

	args = append(args, "--name", name)

	labels := make([]string, 0, len(options.Labels))
	for key, value := range options.Labels {
		labels = append(labels, key+"="+value)
	}

	slices.Sort(labels)

	for _, label := range labels {
		args = append(args, "--label", label)
	}

	if options.Dir != "" {
		args = append(args, "--workdir", options.Dir)
	}

	if withEnv {
		args = append(args, "--env-file", "/dev/stdin")
	}

	if options.User != "" {
		args = append(args, "--user", options.User)
	}

	for _, mount := range options.Mounts {
		args = append(args, "--mount", mountSpec(mount))
	}

	if options.Entrypoint != "" {
		args = append(args, "--entrypoint", options.Entrypoint)
	}

	args = append(args, options.Image)
	args = append(args, options.Args...)

	return args
}

// envFile renders env in the engine's env-file format, which has no quoting.
// Errors never contain a value, because values can be credentials.
func envFile(env map[string]string) (string, error) {
	var file strings.Builder

	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	for _, key := range keys {
		// The engine client quotes a line it cannot read in its message.
		if err := runtime.CheckContainerEnv(key, env[key]); err != nil {
			return "", fmt.Errorf("cannot pass environment variable %q to a container: %w", key, err)
		}

		file.WriteString(key + "=" + env[key] + "\n")
	}

	return file.String(), nil
}

// mountSpec renders a mount for the client's --mount flag, which takes one CSV
// record. The CSV writer quotes paths that contain a comma.
func mountSpec(mount runtime.ContainerMount) string {
	fields := []string{
		"type=" + string(cmp.Or(mount.Type, runtime.MountBind)),
		"source=" + mount.Source,
		"target=" + mount.Target,
	}
	if mount.ReadOnly {
		fields = append(fields, "readonly")
	}

	var spec strings.Builder

	// Writing a record into memory cannot fail.
	writer := csv.NewWriter(&spec)
	_ = writer.Write(fields)
	writer.Flush()

	return strings.TrimSuffix(spec.String(), "\n")
}

// shortID returns the ID in the length the engine client prints.
func shortID(id string) string {
	return id[:min(len(id), 12)]
}
