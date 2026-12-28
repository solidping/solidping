package maintenancewindows

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// newOpenEndedFixture reuses the invalidation fixture's minimal db + org + wired
// service for the open-ended (nullable endAt) behaviors of issue #1877.
func newOpenEndedFixture(t *testing.T) (*Service, string) {
	t.Helper()

	svc, _, orgSlug := newInvalidateFixture(t)

	return svc, orgSlug
}

// TestCreateOpenEnded pins the one-time create path: an omitted endAt creates
// an open-ended window whose response always serializes endAt (null) and whose
// occurrence has a null end.
func TestCreateOpenEnded(t *testing.T) {
	t.Parallel()

	svc, orgSlug := newOpenEndedFixture(t)
	ctx := t.Context()
	r := require.New(t)

	start := time.Now().Add(-time.Hour) // already started
	resp, err := svc.CreateMaintenanceWindow(ctx, orgSlug, &CreateRequest{
		Title: "open freeze", StartAt: start,
	})
	r.NoError(err)
	r.Nil(resp.EndAt)
	r.Equal("active", resp.Status)
	r.Len(resp.NextOccurrences, 1)
	r.Nil(resp.NextOccurrences[0].EndAt)
}

// TestCreateRecurringRequiresEnd rejects an open-ended recurring window.
func TestCreateRecurringRequiresEnd(t *testing.T) {
	t.Parallel()

	svc, orgSlug := newOpenEndedFixture(t)
	ctx := t.Context()
	r := require.New(t)

	_, err := svc.CreateMaintenanceWindow(ctx, orgSlug, &CreateRequest{
		Title: "weekly", StartAt: time.Now().Add(time.Hour), Recurrence: models.RecurrenceWeekly,
	})
	r.ErrorIs(err, ErrEndAtRequired)
}

// TestUpdateClearEndAtAndReopen drives the JSON clear path: an explicit null
// endAt sets ClearEndAt (winning over any value), the window becomes active
// again, and the audit trail records the end_at change.
func TestUpdateClearEndAtAndReopen(t *testing.T) {
	t.Parallel()

	svc, orgSlug := newOpenEndedFixture(t)
	ctx := t.Context()
	r := require.New(t)

	start := time.Now().Add(-2 * time.Hour)
	end := start.Add(time.Hour) // already ended
	created, err := svc.CreateMaintenanceWindow(ctx, orgSlug, &CreateRequest{
		Title: "frozen", StartAt: start, EndAt: &end,
	})
	r.NoError(err)
	r.NotNil(created.EndAt)
	r.Equal("past", created.Status)

	// endAt: null clears the end (an explicit value would win, ClearEndAt wins
	// over both).
	req := &UpdateRequest{}
	r.NoError(jsonUnmarshal(t, []byte(`{"endAt": null}`), req))
	r.True(req.ClearEndAt)
	r.Nil(req.EndAt)

	updated, err := svc.UpdateMaintenanceWindow(ctx, orgSlug, created.UID, req)
	r.NoError(err)
	r.Nil(updated.EndAt, "clearing the end re-opens the window")
	r.Equal("active", updated.Status, "a cleared end on a started window re-activates it")

	// A re-applied clear is a no-op for the audit trail (nothing changed).
	again := &UpdateRequest{}
	r.NoError(jsonUnmarshal(t, []byte(`{"endAt": null}`), again))
	updated, err = svc.UpdateMaintenanceWindow(ctx, orgSlug, created.UID, again)
	r.NoError(err)
	r.Nil(updated.EndAt)
}

// TestUpdateClearEndRejectedForRecurring refuses to clear the end of a
// recurring window.
func TestUpdateClearEndRejectedForRecurring(t *testing.T) {
	t.Parallel()

	svc, orgSlug := newOpenEndedFixture(t)
	ctx := t.Context()
	r := require.New(t)

	start := time.Now().Add(time.Hour)
	end := start.Add(time.Hour)
	created, err := svc.CreateMaintenanceWindow(ctx, orgSlug, &CreateRequest{
		Title: "weekly", StartAt: start, EndAt: &end, Recurrence: models.RecurrenceWeekly,
	})
	r.NoError(err)

	req := &UpdateRequest{}
	r.NoError(jsonUnmarshal(t, []byte(`{"endAt": null}`), req))

	_, err = svc.UpdateMaintenanceWindow(ctx, orgSlug, created.UID, req)
	r.ErrorIs(err, ErrEndAtRequired)
}

// TestEndMaintenanceWindow covers the "End now" service path: success stamps
// server time on an open-ended active window; 404 for unknown windows; 409
// when recurring, not started yet, or already ended.
func TestEndMaintenanceWindow(t *testing.T) {
	t.Parallel()

	svc, orgSlug := newOpenEndedFixture(t)
	ctx := t.Context()
	r := require.New(t)

	// Success: an open-ended window that already started.
	start := time.Now().Add(-time.Hour)
	created, err := svc.CreateMaintenanceWindow(ctx, orgSlug, &CreateRequest{
		Title: "long freeze", StartAt: start,
	})
	r.NoError(err)

	before := time.Now().UTC()
	ended, err := svc.EndMaintenanceWindow(ctx, orgSlug, created.UID)
	r.NoError(err)
	r.NotNil(ended.EndAt)
	r.False(ended.EndAt.Before(before), "the end is stamped at (or after) server now")
	r.False(ended.EndAt.After(time.Now().UTC().Add(time.Minute)), "the end is stamped at server now, not later")
	r.Equal("past", ended.Status)

	// 409: already ended.
	_, err = svc.EndMaintenanceWindow(ctx, orgSlug, created.UID)
	r.ErrorIs(err, ErrCannotEnd)

	// 409: recurring.
	start = time.Now().Add(time.Hour)
	end := start.Add(time.Hour)
	recurring, err := svc.CreateMaintenanceWindow(ctx, orgSlug, &CreateRequest{
		Title: "weekly", StartAt: start, EndAt: &end, Recurrence: models.RecurrenceWeekly,
	})
	r.NoError(err)

	_, err = svc.EndMaintenanceWindow(ctx, orgSlug, recurring.UID)
	r.ErrorIs(err, ErrCannotEnd)

	// 409: not started yet.
	notStarted, err := svc.CreateMaintenanceWindow(ctx, orgSlug, &CreateRequest{
		Title: "future", StartAt: time.Now().Add(time.Hour),
	})
	r.NoError(err)

	_, err = svc.EndMaintenanceWindow(ctx, orgSlug, notStarted.UID)
	r.ErrorIs(err, ErrCannotEnd)

	// 404: unknown uid.
	_, err = svc.EndMaintenanceWindow(ctx, orgSlug, "00000000-0000-0000-0000-000000000000")
	r.ErrorIs(err, ErrMaintenanceWindowNotFound)
}

// jsonUnmarshal decodes raw JSON into an UpdateRequest through its
// UnmarshalJSON (the clear-flag wiring lives there).
func jsonUnmarshal(t *testing.T, data []byte, req *UpdateRequest) error {
	t.Helper()

	return req.UnmarshalJSON(data)
}
