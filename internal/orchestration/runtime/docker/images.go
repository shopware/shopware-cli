package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/logging"
)

// checkImage rejects a reference that the engine's client would read as an
// option.
func checkImage(image string) error {
	if image == "" || strings.HasPrefix(image, "-") {
		return fmt.Errorf("cannot use image %q: not an image reference", image)
	}

	return nil
}

// ErrImageUnavailable reports an image that the engine does not have and
// that could not be pulled.
var ErrImageUnavailable = errors.New("image is not available")

// ensureImage pulls the image when the engine does not have it.
func (r *Runtime) ensureImage(ctx context.Context, image string, progress io.Writer) error {
	_, err := r.runBounded(ctx, runtime.Options{}, "image", "inspect", "--format", "{{.Id}}", image)
	if err == nil {
		return nil
	}

	var refusal engineError
	if !errors.As(err, &refusal) {
		return fmt.Errorf("cannot inspect image %q: %w", image, err)
	}

	// The inspection also fails when the engine is not running. Report that
	// instead of a failed pull.
	if _, err := r.runBounded(ctx, runtime.Options{}, "info"); err != nil {
		return fmt.Errorf("cannot reach container engine: %w", err)
	}

	// A pull can take minutes and not every caller has a stream for its
	// progress, so it is always announced.
	logging.FromContext(ctx).Infof("Pulling container image %s", image)

	if _, err := r.run(ctx, runtime.Options{Stdout: progress}, "pull", image); err != nil {
		return fmt.Errorf("cannot pull image %q: %w: %w", image, ErrImageUnavailable, err)
	}

	return nil
}
