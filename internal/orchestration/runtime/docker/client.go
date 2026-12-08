package docker

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// engineTimeout bounds the engine calls that must finish after cancellation,
// so an unresponsive engine cannot block completion forever. It is a variable
// so tests can replace it.
var engineTimeout = 30 * time.Second

// errEngineTimeout reports an engine call that ran into engineTimeout. It is
// not a deadline of the caller's context and must not read like one.
var errEngineTimeout = errors.New("container engine did not answer in time")

// engineError is the message of an engine client call that exited
// unsuccessfully. Other failures, such as a missing client, keep their own
// error.
type engineError string

func (e engineError) Error() string { return string(e) }

// run executes one engine client call on the host and returns its standard
// output. The client answers on standard output and explains a failure on
// standard error, so both are collected apart. What the client writes also
// reaches the writers of streams. An unsuccessful exit becomes an engineError
// with the client's explanation.
func (r *Runtime) run(ctx context.Context, streams runtime.Options, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	streams.Stdout = collect(&stdout, streams.Stdout)
	streams.Stderr = collect(&stderr, streams.Stderr)

	process, err := r.host.Start(ctx, runtime.Command{Name: r.options.Binary, Args: args}, streams)
	if err != nil {
		return "", err
	}

	result, err := process.Wait()
	if err != nil {
		return "", err
	}

	if result.ExitCode != 0 {
		explanation := cmp.Or(strings.TrimSpace(stderr.String()), fmt.Sprintf("engine client exited with code %d", result.ExitCode))

		return "", engineError(explanation)
	}

	return strings.TrimSpace(stdout.String()), nil
}

// collect returns a writer that fills buffer and passes everything on to
// forward when the caller set one.
func collect(buffer *bytes.Buffer, forward io.Writer) io.Writer {
	if forward == nil {
		return buffer
	}

	return io.MultiWriter(buffer, forward)
}

// runDetached executes an engine client call that must also finish after ctx
// was cancelled, such as creating and removing a container. It keeps ctx's
// values and has its own time limit.
func (r *Runtime) runDetached(ctx context.Context, streams runtime.Options, args ...string) (string, error) {
	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), engineTimeout)
	defer cancel()

	answer, err := r.run(detached, streams, args...)
	if err != nil && detached.Err() != nil {
		return "", errEngineTimeout
	}

	return answer, err
}
