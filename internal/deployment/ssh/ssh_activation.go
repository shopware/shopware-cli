package ssh

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/shopware/shopware-cli/internal/deployment"
)

func (s *SSH) RollbackCandidates(ctx context.Context) ([]deployment.Candidate, error) {
	raw, err := s.rollbackCandidates(ctx)
	candidates := make([]deployment.Candidate, len(raw))
	for i := range raw {
		candidates[i] = raw[i].Candidate
	}
	return candidates, err
}

type sshCandidate struct {
	deployment.Candidate
	SHA256 string `json:"sha256"`
}

func (s *SSH) rollbackCandidates(ctx context.Context) ([]sshCandidate, error) {
	root, err := s.deploymentRoot()
	if err != nil {
		return nil, err
	}
	output, err := s.deploymentCommandOutput(ctx, "deploy", s.rolloutInput(sshRolloutInput{
		Root:    root,
		Current: s.activeLinkName(),
		Action:  sshDeploymentCandidates,
	}))
	if err != nil {
		return nil, fmt.Errorf("discover SSH rollback candidates: %w", err)
	}
	var candidates []sshCandidate
	if err := json.Unmarshal(output, &candidates); err != nil {
		return nil, fmt.Errorf("decode SSH rollback candidates: %w", err)
	}
	return candidates, nil
}

func (s *SSH) ActivateDeployment(ctx context.Context, artifact deployment.Deployment, output io.Writer) (deployment.Rollout, error) {
	root, err := s.deploymentRoot()
	if err != nil {
		return deployment.Rollout{}, err
	}
	if !sshReleaseNamePattern.MatchString(artifact.Reference) {
		return deployment.Rollout{}, fmt.Errorf("invalid retained deployment name %q", artifact.Reference)
	}
	cachetool, err := s.cachetoolInput()
	if err != nil {
		return deployment.Rollout{}, err
	}
	input := sshRolloutInput{
		Action: sshDeploymentActivate, Root: root, Current: s.activeLinkName(),
		Reference: time.Now().UTC().Format("20060102T150405Z") + "-" + rand.Text(),
		Release:   artifact.Reference, Deployment: artifact.Reference,
		Cachetool:    cachetool,
		ProbePHPHost: cachetool == nil,
	}
	return s.runSSHDeployment(ctx, nil, input, output)
}
