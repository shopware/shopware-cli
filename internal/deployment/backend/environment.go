package backend

import (
	"context"
	"errors"
	"slices"

	"github.com/shopware/shopware-cli/internal/shop"
)

// AvailableEnvironments loads the project config and returns sorted names of
// environments that support deployments.
func AvailableEnvironments(ctx context.Context, root, configPath string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if configPath == "" {
		configPath = shop.SearchConfigPath(ctx, root, "")
	}
	cfg, err := shop.ReadConfig(ctx, configPath, false)
	if err != nil {
		return nil, err
	}
	return availableEnvironments(ctx, cfg)
}

func availableEnvironments(ctx context.Context, cfg *shop.Config) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cfg.Environments))
	for name, env := range cfg.Environments {
		if env != nil && constructors[env.Type] != nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return nil, errors.New("cannot select deployment environment: no configured environments support deployments")
	}
	return names, nil
}
