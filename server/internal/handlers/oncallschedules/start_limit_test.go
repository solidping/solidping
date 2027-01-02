package oncallschedules_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/oncallschedules"
)

func TestStartTooOldIsRefused(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	setup := newHandlerSetup(t)
	users := []string{setup.acme.user.UID}
	tooOld := map[string]any{"startAt": time.Now().AddDate(-10, 0, -1)}
	oldEnough := map[string]any{"startAt": time.Now().AddDate(-10, 0, 1)}

	for _, path := range []string{schedulesPath, schedulesPath + "/preview"} {
		body := setup.request(t, http.MethodPost, path, draft("Old", users, tooOld), http.StatusBadRequest, nil)
		r.Contains(body, "VALIDATION_ERROR", path)
		r.Contains(body, "startAt must be less than 10 years ago", path)
	}

	setup.request(t, http.MethodPost, schedulesPath+"/preview", draft("Old", users, oldEnough), http.StatusOK, nil)
	setup.request(t, http.MethodPost, schedulesPath, draft("Old", users, oldEnough), http.StatusCreated, nil)

	// Read back rather than taken from the setup: the database keeps microseconds,
	// and the clock of Linux has nanoseconds.
	before, err := setup.svc.GetScheduleByUID(t.Context(), setup.acme.org.UID, setup.acme.schedule.UID)
	r.NoError(err)

	schedulePath := schedulesPath + "/" + setup.acme.schedule.UID
	body := setup.request(t, http.MethodPatch, schedulePath, tooOld, http.StatusBadRequest, nil)
	r.Contains(body, "startAt must be less than 10 years ago")

	saved, err := setup.svc.GetScheduleByUID(t.Context(), setup.acme.org.UID, setup.acme.schedule.UID)
	r.NoError(err)
	r.True(saved.StartAt.Equal(before.StartAt), "a refused update changes nothing")
}

func TestRepeatedDayIsRefusedOverTheAPI(t *testing.T) {
	t.Parallel()

	setup := newHandlerSetup(t)
	body := draft("Office", []string{setup.acme.user.UID}, map[string]any{
		"activeHours": models.ActiveHours{{Days: []int{0, 0}, From: "09:00", To: "18:00"}},
	})

	for _, path := range []string{schedulesPath, schedulesPath + "/preview"} {
		answer := setup.request(t, http.MethodPost, path, body, http.StatusBadRequest, nil)
		require.Contains(t, answer, "a range names each day once", path)
	}
}

// A schedule saved before the limit still answers, and is still edited: the
// dashboard sends its start back unchanged.
func TestOldScheduleIsStillEdited(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	setup := newHandlerSetup(t)
	org, user := setup.acme.org, setup.acme.user

	old := models.NewOnCallSchedule(org.UID, "Old", "Europe/Paris", models.RotationTypeDaily)
	old.HandoffTime = "09:00"
	old.StartAt = time.Date(1990, 1, 1, 8, 0, 0, 0, time.UTC)
	r.NoError(setup.dbSvc.CreateOnCallSchedule(t.Context(), old))
	r.NoError(setup.dbSvc.ReplaceOnCallScheduleUsers(t.Context(), old.UID, []string{user.UID}))

	path := schedulesPath + "/" + old.UID

	var got scheduleJSON

	setup.request(t, http.MethodGet, path, nil, http.StatusOK, &got)
	r.Equal(user.UID, got.CurrentlyOnCall.UID)

	setup.request(t, http.MethodPatch, path, map[string]any{"name": "Renamed"}, http.StatusOK, nil)
	setup.request(t, http.MethodPatch, path, map[string]any{
		"startAt": old.StartAt, "activeHours": officeHours(),
	}, http.StatusOK, &got)
	r.Equal(officeHours(), got.ActiveHours)

	// The form previews what it edits.
	edited := draft("draft", []string{user.UID}, map[string]any{"uid": old.UID, "startAt": old.StartAt})
	setup.request(t, http.MethodPost, schedulesPath+"/preview", edited, http.StatusOK, nil)

	edited["startAt"] = old.StartAt.Add(time.Hour)
	setup.request(t, http.MethodPost, schedulesPath+"/preview", edited, http.StatusBadRequest, nil)
	setup.request(t, http.MethodPatch, path,
		map[string]any{"startAt": old.StartAt.Add(time.Hour)}, http.StatusBadRequest, nil)
}

// endedOnUser is a database whose reads work, and whose request ends with the last
// of them: what is left to do is the walk.
type endedOnUser struct {
	*failingDB

	end context.CancelFunc
}

func (e *endedOnUser) GetUser(ctx context.Context, uid string) (*models.User, error) {
	user, err := e.failingDB.GetUser(ctx, uid)
	e.end()

	return user, err
}

func TestWalkEndsWithTheRequest(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org := newTestService(t)
	startAt := time.Now().AddDate(-1, 0, 0)
	schedule := newDailySchedule(t, svc, org, startAt, newTestUser(t, dbSvc, org.UID, "alice"))

	for name, ask := range map[string]func(context.Context, *oncallschedules.Service) error{
		"resolve": func(ctx context.Context, svc *oncallschedules.Service) error {
			_, err := svc.Resolve(ctx, schedule.UID, time.Now())

			return err
		},
		"preview": func(ctx context.Context, svc *oncallschedules.Service) error {
			_, err := svc.Preview(ctx, schedule.UID, time.Now(), 24*time.Hour)

			return err
		},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		ending := &endedOnUser{failingDB: &failingDB{Service: dbSvc}, end: cancel}

		err := ask(ctx, oncallschedules.NewService(ending))
		r.ErrorIs(err, context.Canceled, name)
		r.True(oncallschedules.IsLookupFailure(err), "a page whose job is interrupted is retried")
	}
}
