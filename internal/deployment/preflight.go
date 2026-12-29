package deployment

import (
	"context"
	"fmt"
)

type PreflightAction string

const (
	PreflightRollout  PreflightAction = "rollout"
	PreflightRollback PreflightAction = "rollback"
)

// PreflightEmphasis conveys semantic visual importance for a target field
// without coupling backends or domain types to terminal styling libraries.
type PreflightEmphasis uint8

const (
	PreflightEmphasisNone PreflightEmphasis = iota
	PreflightEmphasisTitle
	PreflightEmphasisBold
)

type PreflightOptions struct {
	Action      PreflightAction
	Environment string
	Deployment  Deployment
}

// Preflight describes the resolved local source and configured remote targets.
// It does not connect to remote targets or check their readiness.
type Preflight struct {
	ProjectDirectory string
	ConfigPath       string
	ArchivePath      string
	Targets          []PreflightTarget
}

// PreflightTarget contains ordered, backend-provided details for one target.
type PreflightTarget struct {
	Fields []PreflightField
}

type PreflightField struct {
	Label    string
	Value    string
	Emphasis PreflightEmphasis
}

type PreflightProvider interface {
	DeploymentPreflight(context.Context, Deployment, PreflightAction) (Preflight, error)
}

// ResolvePreflight asks backend for its preview when it supports PreflightProvider.
// Backends without this optional capability return ok=false with a nil error.
func ResolvePreflight(ctx context.Context, backend Backend, options PreflightOptions) (Preflight, bool, error) {
	if err := ctx.Err(); err != nil {
		return Preflight{}, false, err
	}
	provider, ok := backend.(PreflightProvider)
	if !ok {
		return Preflight{}, false, nil
	}
	preview, err := provider.DeploymentPreflight(ctx, options.Deployment, options.Action)
	if err != nil {
		return Preflight{}, false, fmt.Errorf("cannot prepare deployment preflight: %w", err)
	}
	return preview, true, nil
}
