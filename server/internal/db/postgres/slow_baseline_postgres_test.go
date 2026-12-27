package postgres

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestSlowBaselineMigration_Postgres is the Postgres twin of the SQLite test: a
// check from before the slow-baseline section of 069 stays off. It also pins
// the round trip of the evaluator's two columns through UpdateCheck.
func TestSlowBaselineMigration_Postgres(t *testing.T) {
	t.Parallel()

	s := newDegradedNullablePG(t)
	r := require.New(t)
	ctx := t.Context()

	org := models.NewOrganization("slow-baseline-pg", "Slow Baseline PG")
	r.NoError(s.CreateOrganization(ctx, org))

	_, err := s.db.ExecContext(ctx, `alter table checks
		drop column slow_baseline_at, drop column slow_baseline, drop column slow_auto`)
	r.NoError(err)

	const oldUID = "00000000-0000-4000-8000-000000000069"

	_, err = s.db.ExecContext(ctx,
		`insert into checks (uid, organization_uid, slug, type, config, period, degraded_enabled)
		 values (?, ?, 'old', 'http', '{}', '1 minute', true)`, oldUID, org.UID)
	r.NoError(err)

	_, err = s.db.ExecContext(ctx, migrationSection(t, "slow-baseline"))
	r.NoError(err)

	old, err := s.GetCheck(ctx, org.UID, oldUID)
	r.NoError(err)
	r.False(old.SlowAuto)
	r.Nil(old.SlowBaseline, "NULL reads as never computed")
	r.Nil(old.SlowBaselineAt)

	fresh := models.NewCheck(org.UID, "fresh", "http")
	r.NoError(s.CreateCheck(ctx, fresh))

	at := time.Now().Truncate(time.Millisecond)
	off := false

	for _, baseline := range []models.SlowBaseline{
		{}, {"eu-paris": {UsualMs: 320, Samples: 1440}, "": {UsualMs: 5, Samples: 20}},
	} {
		r.NoError(s.UpdateCheck(ctx, fresh.UID, &models.CheckUpdate{SlowBaseline: baseline, SlowBaselineAt: &at}))

		stored, getErr := s.GetCheck(ctx, org.UID, fresh.UID)
		r.NoError(getErr)
		r.True(stored.SlowAuto, "on for a new check, and an evaluator write leaves it alone")
		r.Equal(baseline, stored.SlowBaseline)
		r.WithinDuration(at, *stored.SlowBaselineAt, 0)
	}

	r.NoError(s.UpdateCheck(ctx, fresh.UID, &models.CheckUpdate{SlowAuto: &off}))

	stored, err := s.GetCheck(ctx, org.UID, fresh.UID)
	r.NoError(err)
	r.False(stored.SlowAuto)
	r.Len(stored.SlowBaseline, 2, "a config write leaves the evaluator's state alone")
}
