package manifestapply_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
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
