package local

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// outputs copies output to caller writers through runtime-owned pipes. Owning
// the pipes lets the runtime report truncated output even after a failed exit,
// which os/exec's own copying would hide behind the exit error. Separate
// writers are written concurrently, as in os/exec.
type outputs struct {
	pipes  []*outputPipe
	copies sync.WaitGroup
}

type outputPipe struct {
	name   string
	reader *os.File
	writer *os.File // The child's end, closed in this process after start.
	target io.Writer
	err    error // Written only by this pipe's copy.
}

// add returns the stream os/exec should use. Nil and files are passed through.
// Workers that write to a caller's file are not waited for, because the runtime
// has no pipe there.
func (o *outputs) add(name string, target io.Writer) (io.Writer, error) {
	if _, ok := target.(*os.File); ok || target == nil {
		return target, nil
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("cannot create %s pipe: %w", name, err)
	}

	o.pipes = append(o.pipes, &outputPipe{
		name:   name,
		reader: reader,
		writer: writer,
		target: target,
	})

	return writer, nil
}

// start closes the child's pipe ends in this process and starts copying.
func (o *outputs) start() {
	for _, pipe := range o.pipes {
		_ = pipe.writer.Close()
		o.copies.Go(pipe.copy)
	}
}

// copy closes its reader when it stops, so a command still writing after a
// failed forward sees a broken pipe instead of blocking.
func (pipe *outputPipe) copy() {
	defer func() { _ = pipe.reader.Close() }()

	_, err := io.Copy(pipe, pipe.reader)

	// A closed reader means wait gave up on the remaining output.
	if pipe.err == nil && err != nil && !errors.Is(err, os.ErrClosed) {
		pipe.err = fmt.Errorf("cannot read %s: %w", pipe.name, err)
	}
}

// Write forwards to the caller's writer and records a failed or short write.
func (pipe *outputPipe) Write(data []byte) (int, error) {
	n, err := pipe.target.Write(data)
	if err == nil && n < len(data) {
		err = io.ErrShortWrite
	}

	if err != nil {
		pipe.err = fmt.Errorf("cannot forward %s: %w", pipe.name, err)
	}

	return n, err
}

// wait discards output still pending after waitDelay. A write that never
// returns still blocks it.
func (o *outputs) wait() error {
	copied := make(chan struct{})
	go func() {
		o.copies.Wait()
		close(copied)
	}()

	select {
	case <-copied:
	case <-time.After(waitDelay):
	}

	// Forwarding that finished right at the delay discarded nothing.
	var errs []error
	select {
	case <-copied:
	default:
		errs = append(errs, fmt.Errorf("cannot finish output forwarding: %w", runtime.ErrOutputDiscarded))

		for _, pipe := range o.pipes {
			_ = pipe.reader.Close()
		}

		<-copied
	}

	for _, pipe := range o.pipes {
		errs = append(errs, pipe.err)
	}

	return errors.Join(errs...)
}

// close releases all pipes when the command could not start.
func (o *outputs) close() {
	for _, pipe := range o.pipes {
		_ = pipe.reader.Close()
		_ = pipe.writer.Close()
	}
}
