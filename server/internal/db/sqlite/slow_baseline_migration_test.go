package sqlite

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSlowBaselineMigrationLeavesExistingChecksOff runs the slow-baseline
// section of 069 over a check that was there before it (spec 2026-12-26-04):
// upgrading must never start notifying. It goes through the section's own down
// half, so both halves run.
func TestSlowBaselineMigrationLeavesExistingChecksOff(t *testing.T) {
	t.Parallel()

	ctx, svc, org := migratedSQLite(t)
	r := require.New(t)

	_, err := svc.DB().ExecContext(ctx, findMigrationSection(t, "down", "slow-baseline"))
	r.NoError(err)
	r.False(tableColumns(ctx, t, svc, "checks")["slow_auto"])

	_, err = svc.DB().ExecContext(ctx,
		`insert into checks (uid, organization_uid, slug, type, config, period, degraded_enabled)
		 values ('c-old', ?, 'old', 'http', '{}', '00:01:00', true)`, org)
	r.NoError(err)

	_, err = svc.DB().ExecContext(ctx, migrationSection(t, "slow-baseline"))
	r.NoError(err)

	old, err := svc.GetCheck(ctx, org, "c-old")
	r.NoError(err)
	r.True(old.DegradedEnabled)
	r.False(old.SlowAuto)
	r.Nil(old.SlowBaseline, "NULL reads as never computed")
	r.Nil(old.SlowBaselineAt)
}
