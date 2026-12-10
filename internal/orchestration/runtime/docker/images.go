package docker

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/logging"
)

// ensureImage pulls the image when the engine does not have it. Any inspection
// the engine refuses leads to a pull, whose message then names the actual
// problem. An engine that does not answer the inspection is no refusal.
func (r *Runtime) ensureImage(ctx context.Context, image string, progress io.Writer) error {
	_, err := r.runBounded(ctx, runtime.Options{}, "image", "inspect", "--format", "{{.Id}}", image)
	if err == nil {
		return nil
	}

	var refusal engineError
	if !errors.As(err, &refusal) {
		return fmt.Errorf("cannot inspect image %q: %w", image, err)
	}

	// A pull can take minutes and not every caller has a stream for its
	// progress, so it is always announced.
	logging.FromContext(ctx).Infof("Pulling container image %s", image)

	if _, err := r.run(ctx, runtime.Options{Stdout: progress}, "pull", image); err != nil {
		return fmt.Errorf("cannot pull image %q: %w", image, err)
	}

	return nil
}
