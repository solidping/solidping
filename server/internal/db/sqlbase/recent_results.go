package sqlbase

import (
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// RecentResultsTierPredicate is the restated side of the raw/rollup index split
// for one branch, as the operator+literal following `res.period_type`. Validate
// has already ruled out models.PeriodTierMixed; the default is there so a new
// tier side can never silently produce an unindexable branch.
func RecentResultsTierPredicate(tier *models.RecentResultsTier) string {
	if models.PeriodTypesTierSide(tier.PeriodTypes) == models.PeriodTierRaw {
		return "= '" + models.PeriodTypeRaw + "'"
	}

	return "!= '" + models.PeriodTypeRaw + "'"
}
