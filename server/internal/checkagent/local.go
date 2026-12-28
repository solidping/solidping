package checkagent

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/configregistry"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// LooksAtItsAgent is checkerdef.LooksAtItsAgent on a raw config.
func LooksAtItsAgent(checkType string, config map[string]any) bool {
	typ := checkerdef.CheckType(checkType)

	cfg, known := configregistry.ParseConfig(typ)
	if known && cfg.FromMap(config) != nil {
		cfg = nil
	}

	return checkerdef.LooksAtItsAgent(typ, cfg, config)
}

// LocalCheck is a check that looks at its agent's machine while any agent of
// its location may run it.
type LocalCheck struct {
	UID  string  `json:"uid"`
	Slug *string `json:"slug,omitempty"`
	Name *string `json:"name,omitempty"`
}

// LocalChecks lists those checks per private region, for the offer to keep
// them on one agent. Templates are left out: they do not run.
func LocalChecks(ctx context.Context, idb bun.IDB, orgUID string) (map[string][]LocalCheck, error) {
	var rows []*models.Check

	if err := idb.NewSelect().Model(&rows).
		Column("uid", "slug", "name", "type", "config", "regions").
		Where("organization_uid = ?", orgUID).
		Where("agent_uid IS NULL").
		Where("deleted_at IS NULL").
		Where(db.NotTemplateCheckSQL("uid")).
		Order("name", "uid").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("list the checks of private locations: %w", err)
	}

	byRegion := map[string][]LocalCheck{}

	for _, check := range rows {
		if len(check.Regions) != 1 || !regions.IsPrivateRegion(check.Regions[0]) ||
			!LooksAtItsAgent(check.Type, check.Config) {
			continue
		}

		region := check.Regions[0]
		byRegion[region] = append(byRegion[region], LocalCheck{UID: check.UID, Slug: check.Slug, Name: check.Name})
	}

	return byRegion, nil
}
