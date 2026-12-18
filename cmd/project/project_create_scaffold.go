package project

import (
	"context"
	"strconv"

	"github.com/shopware/shopware-cli/internal/shop"
	"github.com/shopware/shopware-cli/internal/system"
	"github.com/shopware/shopware-cli/internal/tracking"
)

func scaffoldProject(ctx context.Context, opts *createOptions, chosenVersion string) (*shop.ProjectFolder, error) {
	go tracking.Track(ctx, tracking.EventProjectCreate, map[string]string{
		tracking.TagVersion:                  opts.selectedVersion,
		tracking.TagDeployment:               opts.selectedDeployment,
		tracking.TagCI:                       opts.selectedCI,
		tracking.TagDocker:                   strconv.FormatBool(opts.useDocker),
		tracking.TagWithElasticsearch:        strconv.FormatBool(opts.withElasticsearch),
		tracking.TagWithAMQP:                 strconv.FormatBool(opts.withAMQP),
		tracking.TagWithAgenticCommerce:      strconv.FormatBool(opts.withAgenticCommerce),
		tracking.TagAgenticCommerceSupported: strconv.FormatBool(shop.SupportsAgenticCommerce(chosenVersion)),
		tracking.TagInteractive:              strconv.FormatBool(opts.interactive),
	})

	scaffold := newShopwareProjectScaffold(opts, chosenVersion)
	scaffold.SymfonyCLIInstalled = !opts.useDocker && system.IsSymfonyCliInstalled()

	return scaffold.ScaffoldWithCleanup(ctx)
}

func newShopwareProjectScaffold(opts *createOptions, chosenVersion string) shop.ShopwareProjectScaffold {
	return shop.ShopwareProjectScaffold{
		ProjectFolder:      opts.projectFolder,
		Version:            chosenVersion,
		DeploymentMethod:   opts.selectedDeployment,
		CISystem:           opts.selectedCI,
		PHPVersion:         opts.phpVersion,
		UseDocker:          opts.useDocker,
		UseElasticsearch:   opts.withElasticsearch,
		UseAMQP:            opts.withAMQP,
		UseAgenticCommerce: opts.withAgenticCommerce,
		NoAudit:            opts.noAudit,
		ComposeProjectName: opts.composeProjectName,
	}
}
