package ssh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/shopware/shopware-cli/internal/deployment"
)

// PruneDeployments applies remote retention under the deployment lock.
func (s *SSH) PruneDeployments(ctx context.Context, options deployment.DeploymentPruneOptions) (deployment.DeploymentPruneResult, error) {
	var result deployment.DeploymentPruneResult
	if options.Keep < 0 {
		return result, errors.New("deployment retention count must not be negative")
	}
	root, err := s.deploymentRoot()
	if err != nil {
		return result, err
	}
	output, err := s.deploymentCommandOutput(ctx, "prune", struct {
		Root    string `json:"root"`
		Current string `json:"current"`
		deployment.DeploymentPruneOptions
	}{Root: root, Current: s.activeLinkName(), DeploymentPruneOptions: options})
	// A failed remote cleanup can still report confirmed removals.
	var decodeErr error
	if len(output) > 0 {
		decodeErr = json.Unmarshal(output, &result)
		if decodeErr != nil {
			result = deployment.DeploymentPruneResult{}
		}
	} else if err == nil {
		decodeErr = errors.New("empty response")
	}
	if err != nil {
		return result, fmt.Errorf("cannot prune SSH deployments: %w", errors.Join(err, decodeErr))
	}
	if decodeErr != nil {
		return deployment.DeploymentPruneResult{}, fmt.Errorf("cannot decode SSH prune result: %w", decodeErr)
	}
	return result, nil
}
