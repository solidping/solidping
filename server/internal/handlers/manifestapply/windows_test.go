package manifestapply_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/handlers/statusupdates"
)

// TestApplyOpenEndedWindowIdempotent pins issue #1877: a manifest window
// without endAt creates an open-ended row (NULL end_at), export round-trips
// it without an end, and re-applying the manifest clears the stored end again
// (the manifest is authoritative), so repeated applies converge and count as
// unchanged once settled.
func TestApplyOpenEndedWindowIdempotent(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	e := setup(t)

	doc := manifest("prod")
	win := window("nightly")
	win.EndAt = nil // open-ended one-time window
	doc.MaintenanceWindows = []checks.ExportMaintenanceWindow{win}

	res := e.mustApply(t, doc, checks.ApplyOptions{})
	r.Empty(res.Errors)
	r.Equal(1, res.Created)

	windows := e.windows(t)
	r.Len(windows, 1)
	r.Nil(windows[0].EndAt, "a manifest window without endAt is open-ended")

	// Give the stored row an end behind the manifest's back, then re-apply:
	// the manifest clears it (authoritative) and reports the update.
	end := windowStart().Add(3 * time.Hour)
	r.NoError(e.db.UpdateMaintenanceWindow(t.Context(), windows[0].UID,
		&models.MaintenanceWindowUpdate{EndAt: &end}))

	res = e.mustApply(t, doc, checks.ApplyOptions{})
	r.Equal(1, res.Updated)

	windows = e.windows(t)
	r.Len(windows, 1)
	r.Nil(windows[0].EndAt, "the manifest clears the stored end")

	// Now settled: a further apply changes nothing.
	res = e.mustApply(t, doc, checks.ApplyOptions{})
	r.Zero(res.Created)
	r.Zero(res.Updated)

	// Export leaves endAt out for the open-ended window.
	exported, err := e.svc.Export(t.Context(), orgSlug)
	r.NoError(err)
	r.Len(exported.MaintenanceWindows, 1)
	r.Nil(exported.MaintenanceWindows[0].EndAt)
}

// coverageNotifier records how many checks the window had when it was announced.
type coverageNotifier struct {
	dbSvc  db.Service
	window func() string
	counts chan int
}

func (c *coverageNotifier) NotifyStatusUpdate(ctx context.Context, _ *statusupdates.SubscriberUpdateEvent) {
	attached, err := c.dbSvc.ListMaintenanceWindowChecks(ctx, c.window())
	if err != nil {
		attached = nil
	}

	c.counts <- len(attached)
}

// TestApplyAnnouncesWindowWithItsChecks: the announcement goes to the followers
// of what the window covers, so the checks are set before it is sent, on a
// create and on an update.
func TestApplyAnnouncesWindowWithItsChecks(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	e := setup(t)

	yes := true
	quiet := window("quiet")
	loud := window("loud", "api")
	loud.NotifySubscribers = &yes
	loud.StatusPages, quiet.StatusPages = []string{"public"}, []string{"public"}

	doc := manifest("prod")
	doc.Checks = []checks.ExportCheck{check("api")}
	doc.StatusPages = []checks.ExportStatusPage{page("public")}
	doc.MaintenanceWindows = []checks.ExportMaintenanceWindow{loud}

	announced := "loud"
	recorder := &coverageNotifier{dbSvc: e.db, counts: make(chan int, 4), window: func() string {
		for _, row := range e.windows(t) {
			if row.Slug != nil && *row.Slug == announced {
				return row.UID
			}
		}

		return ""
	}}
	e.windowsSvc.SetSubscriberNotifier(recorder)

	wait := func() int {
		select {
		case count := <-recorder.counts:
			return count
		case <-time.After(10 * time.Second):
			r.Fail("no announcement")

			return 0
		}
	}

	e.mustApply(t, doc, checks.ApplyOptions{})
	r.Equal(1, wait())

	doc.MaintenanceWindows = append(doc.MaintenanceWindows, quiet)
	e.mustApply(t, doc, checks.ApplyOptions{})
	r.Empty(recorder.counts)

	announced = "quiet"
	doc.MaintenanceWindows[1].Checks = []string{"api"}
	doc.MaintenanceWindows[1].NotifySubscribers = &yes
	e.mustApply(t, doc, checks.ApplyOptions{})
	r.Equal(1, wait())
}
