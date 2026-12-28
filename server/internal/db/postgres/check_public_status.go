package postgres

import (
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/schema"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// checkStatusExpr is the status of a check aliased `c`, in the given view. The
// public one is models.Check.PublicStatus in SQL: change them together.
func checkStatusExpr(view models.CheckStatusView) schema.QueryWithArgs {
	if view != models.CheckStatusViewPublic {
		return bun.SafeQuery("c.status")
	}

	return bun.SafeQuery(
		"CASE WHEN c.status = ? AND coalesce(c.sample_state, '') <> ?"+
			" AND c.last_result_at - c.status_changed_at >= make_interval(secs => ?)"+
			" THEN ? ELSE c.status END",
		models.CheckStatusValidating, models.SampleStatePending,
		int(models.PublicFailureDelay.Seconds()), models.CheckStatusDegraded,
	)
}
