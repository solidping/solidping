package postgres

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlbase"
	"github.com/fclairamb/solidping/server/internal/testsupport"
)

// seedOldestResults gives a check a created marker, then an up run, both old,
// and a recent run. It returns the start of the old up run.
func seedOldestResults(t *testing.T, s *Service, orgUID, checkUID string, age time.Duration) time.Time {
	t.Helper()

	now := time.Now().UTC().Truncate(time.Second)
	region := "eu-west"

	for _, row := range []struct {
		status models.ResultStatus
		start  time.Time
	}{
		{models.ResultStatusCreated, now.Add(-age - time.Hour)},
		{models.ResultStatusUp, now.Add(-age)},
		{models.ResultStatusUp, now.Add(-time.Minute)},
	} {
		result := models.NewResult(orgUID, checkUID, row.status, 1)
		result.PeriodStart = row.start
		result.Region = &region
		require.NoError(t, s.CreateResult(t.Context(), result))
	}

	return now.Add(-age)
}

func oldestResultsFilter(orgUID, periodType string) *models.OldestResultsFilter {
	return &models.OldestResultsFilter{
		OrganizationUID: orgUID,
		PeriodType:      periodType,
		Before:          time.Now().UTC().Add(-24 * time.Hour),
		ExcludeStatuses: []int{int(models.ResultStatusCreated), int(models.ResultStatusRunning)},
		Limit:           1000,
	}
}

// assertOldestResults pins what the query returns: one row per check that has a
// matching one, oldest first, no marker, nothing from another org.
func assertOldestResults(t *testing.T, s *Service) {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()

	org := models.NewOrganization("oldest-org", "Oldest Org")
	r.NoError(s.CreateOrganization(ctx, org))

	other := models.NewOrganization("oldest-other", "Other Org")
	r.NoError(s.CreateOrganization(ctx, other))

	newCheck := func(orgUID, slug string) string {
		check := models.NewCheck(orgUID, slug, "http")
		r.NoError(s.CreateCheck(ctx, check))

		return check.UID
	}

	newer, older := newCheck(org.UID, "newer"), newCheck(org.UID, "older")
	newerStart := seedOldestResults(t, s, org.UID, newer, 30*time.Hour)
	olderStart := seedOldestResults(t, s, org.UID, older, 40*time.Hour)

	// No old run, and a check of another organization: neither is returned.
	newCheck(org.UID, "empty")
	seedOldestResults(t, s, other.UID, newCheck(other.UID, "foreign"), 50*time.Hour)

	filter := oldestResultsFilter(org.UID, models.PeriodTypeRaw)
	rows, err := s.ListOldestResultPerCheck(ctx, filter)
	r.NoError(err)
	r.Len(rows, 2)
	r.Equal(older, rows[0].CheckUID)
	r.True(olderStart.Equal(rows[0].PeriodStart))
	r.Equal("eu-west", *rows[0].Region)
	r.Equal(newer, rows[1].CheckUID)
	r.True(newerStart.Equal(rows[1].PeriodStart))

	filter.Limit = 1
	rows, err = s.ListOldestResultPerCheck(ctx, filter)
	r.NoError(err)
	r.Len(rows, 1)
	r.Equal(older, rows[0].CheckUID)

	rows, err = s.ListOldestResultPerCheck(ctx, oldestResultsFilter(org.UID, models.PeriodTypeHour))
	r.NoError(err)
	r.Empty(rows)
}

func TestListOldestResultPerCheck_Postgres(t *testing.T) {
	t.Parallel()

	assertOldestResults(t, newTier1ServicePG(t, testsupport.FreePort(t)))
}

// TestListOldestResultPerCheckUsesIndexes_Postgres: finding the buckets to roll
// up descends an index per check. The query it replaces read and sorted the
// whole raw history of the org; it runs here as the control that shows the
// fixture is large enough for the plan to matter.
func TestListOldestResultPerCheckUsesIndexes_Postgres(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	s := newTier1ServicePG(t, testsupport.FreePort(t))

	org := models.NewOrganization("oldest-plan-org", "Oldest Plan Org")
	r.NoError(s.CreateOrganization(ctx, org))
	seedRecentResultsChecks(ctx, t, s, org.UID, "oldest-plan", 20)

	_, err := s.db.ExecContext(ctx, "ANALYZE results")
	r.NoError(err)

	filter := oldestResultsFilter(org.UID, models.PeriodTypeRaw)
	filter.Before = time.Now().UTC().Add(-time.Hour)

	for periodType, index := range map[string]string{
		models.PeriodTypeRaw:  "results_raw_idx",
		models.PeriodTypeHour: "results_aggregated_idx",
		models.PeriodTypeDay:  "results_aggregated_idx",
	} {
		filter.PeriodType = periodType
		query, args := oldestResultPerCheckSQL(filter)
		plan := explainSQL(ctx, t, s, s.db.NewRaw(query, args...).String())

		r.NotContains(plan, "Seq Scan on results", "%s:\n%s", periodType, plan)
		r.Contains(plan, index, "%s:\n%s", periodType, plan)
		r.Contains(indexCondLine(plan), "check_uid", "%s:\n%s", periodType, plan)
	}

	var rows []*models.Result

	control := explainSQL(ctx, t, s, sqlbase.ListResultsQuery(s.db, &rows, &models.ListResultsFilter{
		OrganizationUID:    org.UID,
		PeriodTypes:        []string{models.PeriodTypeRaw},
		PeriodEndBefore:    &filter.Before,
		ExcludeStatuses:    filter.ExcludeStatuses,
		RequireCheckExists: true,
		Limit:              100,
	}).String())
	r.Contains(control, "Seq Scan on results", control)
}
