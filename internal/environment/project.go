package environment

import (
	"context"
	"slices"

	"github.com/shopware/shopware-cli/internal/shop"
)

// Project pairs an effective project configuration with its machine-local results.
type Project struct {
	Path   string
	Config *shop.Config
	Store  *Store
}

// ReadProject exposes the legacy top-level shop as local for listing and
// testing, using the same fallback as commands without an explicit -e.
func ReadProject(ctx context.Context, path string) (*Project, error) {
	cfg, err := shop.ReadConfig(ctx, path, false)
	if err != nil {
		return nil, err
	}
	if cfg.HasDeprecatedTopLevelShop() {
		local, err := cfg.ResolveEnvironment("")
		if err != nil {
			return nil, err
		}
		if cfg.Environments == nil {
			cfg.Environments = make(map[string]*shop.EnvironmentConfig)
		}
		cfg.Environments["local"] = local
	}
	return &Project{
		Path:   path,
		Config: cfg,
		Store:  OpenStore(path),
	}, nil
}

// Names lists configured targets in a stable order for batch tests.
func (p *Project) Names() []string {
	names := make([]string, 0, len(p.Config.Environments))
	for name, env := range p.Config.Environments {
		if env != nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// RunTests resolves every name before the first connection, then records each
// result as it arrives. A failed check does not stop the remaining tests.
func (p *Project) RunTests(ctx context.Context, names []string, probe SSHProber, report func(Result)) ([]Result, error) {
	targets := make([]*shop.EnvironmentConfig, 0, len(names))
	for _, name := range names {
		env, err := p.Config.ResolveEnvironment(name)
		if err != nil {
			return nil, err
		}
		targets = append(targets, env)
	}
	results := make([]Result, 0, len(names))
	for i, name := range names {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		result := Test(ctx, name, targets[i], probe)
		if err := ctx.Err(); err != nil {
			return results, err
		}
		if err := p.Store.Record(targets[i], result); err != nil {
			return results, err
		}
		results = append(results, result)
		if report != nil {
			report(result)
		}
	}
	return results, nil
}
