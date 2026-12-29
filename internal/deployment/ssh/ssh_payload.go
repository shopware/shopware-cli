package ssh

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"sync"

	orchestrationexecutor "github.com/shopware/shopware-cli/internal/orchestration/executor"
	"github.com/shopware/shopware-cli/internal/phar"
)

//go:embed php
var deploymentPHP embed.FS

var (
	payloadCacheMu sync.Mutex
	payloadCache   = make(map[string]*phar.Payload)
)

// deploymentPayload packages the PHP sources with php/commands/<command>.php as
// entrypoint and caches the immutable payload per command name.
func deploymentPayload(command string) (*phar.Payload, error) {
	payloadCacheMu.Lock()
	defer payloadCacheMu.Unlock()

	if cached, ok := payloadCache[command]; ok {
		return cached, nil
	}

	source, err := fs.Sub(deploymentPHP, "php")
	if err != nil {
		return nil, fmt.Errorf("cannot read deployment PHP files: %w", err)
	}
	payload, err := phar.Build(source, "commands/"+command+".php")
	if err != nil {
		return nil, err
	}
	payloadCache[command] = payload
	return payload, nil
}

// runDeploymentCommand runs a packaged command to completion and writes its
// stdout to output. Options are sent as JSON: as an argument by default, or
// after the archive on stdin when they are secret. A failure includes what the
// remote command reported on stderr.
func (s *SSH) runDeploymentCommand(ctx context.Context, command string, options any, secret bool, output io.Writer) error {
	if s.runner == nil {
		return errors.New("cannot run deployment command: SSH runtime is not configured")
	}
	data, err := json.Marshal(options)
	if err != nil {
		return err
	}
	payload, err := deploymentPayload(command)
	if err != nil {
		return err
	}
	var args []string
	if !secret {
		args = []string{string(data)}
	}
	stdin := payload.Stdin()
	if secret {
		stdin = io.MultiReader(stdin, bytes.NewReader(data))
	}
	var stderr bytes.Buffer
	_, err = orchestrationexecutor.New(s.runner).Command("php", payload.PHPArgs(args...)...).Run(ctx, orchestrationexecutor.Options{
		Stdin:  stdin,
		Stdout: output,
		Stderr: &stderr,
	})
	if err != nil {
		err = errors.Join(ctx.Err(), err)
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return fmt.Errorf("%s: %w", message, err)
		}
		return err
	}
	return nil
}

// deploymentCommandOutput returns the stdout of a packaged command. Output
// written before a failure is returned together with the error.
func (s *SSH) deploymentCommandOutput(ctx context.Context, command string, options any) ([]byte, error) {
	var stdout bytes.Buffer
	err := s.runDeploymentCommand(ctx, command, options, false, &stdout)
	return stdout.Bytes(), err
}
