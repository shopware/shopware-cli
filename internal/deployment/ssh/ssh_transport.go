package ssh

import (
	"context"

	"github.com/shopware/shopware-cli/internal/executor"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

// remotePHPRuntime runs remote PHP payloads over SSH through a host runtime.
type remotePHPRuntime struct {
	host      runtime.Runtime
	transport *executor.SSHExecutor
}

var _ runtime.Runtime = remotePHPRuntime{}

func (r remotePHPRuntime) Start(ctx context.Context, command runtime.Command, options runtime.Options) (runtime.Process, error) {
	return r.host.Start(ctx, runtime.Command{
		Name: "ssh",
		Args: r.transport.RemotePHPCommandArgs(command.Args...),
	}, options)
}
