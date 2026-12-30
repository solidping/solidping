package dbcontract

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// runResultsAgentFilter checks ListResultsFilter.AgentUIDs on both engines:
// raw rows run by those workers only, through a cursor, and nothing at all for
// an empty list.
func runResultsAgentFilter(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	check := models.NewCheck(fix.org.UID, "results-agent-filter", "http")
	must.NoError(svc.CreateCheck(ctx, check))

	workerA := models.NewWorker("agent-filter-a", "a")
	workerB := models.NewWorker("agent-filter-b", "b")

	workers := []*models.Worker{workerA, workerB}
	for i, worker := range workers {
		registered, err := svc.RegisterOrUpdateWorker(ctx, worker)
		must.NoError(err)

		workers[i] = registered
	}

	uidA, uidB := workers[0].UID, workers[1].UID
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

	add := func(at time.Time, periodType string, workerUID *string) string {
		status := int(models.ResultStatusUp)
		result := &models.Result{
			UID: uuid.Must(uuid.NewV7()).String(), OrganizationUID: fix.org.UID, CheckUID: check.UID,
			PeriodType: periodType, PeriodStart: at, Status: &status, WorkerUID: workerUID, CreatedAt: at,
		}
		if periodType != models.PeriodTypeRaw {
			end := at.Add(time.Hour)
			result.PeriodEnd = &end
		}

		must.NoError(svc.CreateResult(ctx, result))

		return result.UID
	}

	oldA := add(base, models.PeriodTypeRaw, &uidA)
	fromB := add(base.Add(time.Minute), models.PeriodTypeRaw, &uidB)
	newA := add(base.Add(2*time.Minute), models.PeriodTypeRaw, &uidA)
	add(base.Add(3*time.Minute), models.PeriodTypeRaw, nil)
	add(base.Add(4*time.Minute), models.PeriodTypeHour, &uidA)

	list := func(edit func(*models.ListResultsFilter)) []string {
		filter := &models.ListResultsFilter{
			OrganizationUID: fix.org.UID, CheckUIDs: []string{check.UID}, Limit: 10,
		}
		edit(filter)

		resp, err := svc.ListResults(ctx, filter)
		must.NoError(err)

		uids := make([]string, 0, len(resp.Results))
		for _, row := range resp.Results {
			uids = append(uids, row.UID)
		}

		return uids
	}

	must.Equal([]string{newA, oldA}, list(func(f *models.ListResultsFilter) { f.AgentUIDs = []string{uidA} }))
	must.Equal([]string{newA, fromB, oldA},
		list(func(f *models.ListResultsFilter) { f.AgentUIDs = []string{uidA, uidB} }))
	must.Empty(list(func(f *models.ListResultsFilter) { f.AgentUIDs = []string{} }))
	must.Empty(list(func(f *models.ListResultsFilter) { f.AgentUIDs = []string{uuid.NewString()} }))
	must.Empty(list(func(f *models.ListResultsFilter) {
		f.AgentUIDs = []string{uidA}
		f.PeriodTypes = []string{models.PeriodTypeHour}
	}))
	must.Equal([]string{oldA}, list(func(f *models.ListResultsFilter) {
		f.AgentUIDs = []string{uidA}
		cursorTime := base.Add(2 * time.Minute)
		f.CursorTimestamp, f.CursorUID = &cursorTime, &newA
	}))
}
