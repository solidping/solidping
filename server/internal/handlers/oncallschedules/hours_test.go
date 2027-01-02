package oncallschedules_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/oncallschedules"
	"github.com/fclairamb/solidping/server/internal/oncall"
)

const schedulesPath = "/api/v1/orgs/test/on-call-schedules"

func officeHours() models.ActiveHours {
	return models.ActiveHours{{Days: []int{0, 1, 2, 3, 4}, From: "09:00", To: "18:00"}}
}

// farFromNow is a minute that is always more than a day away from now.
func farFromNow() models.ActiveHours {
	day := (int(time.Now().UTC().Weekday()) + 6 + 3) % 7

	return models.ActiveHours{{Days: []int{day}, From: "12:00", To: "12:01"}}
}

type scheduleJSON struct {
	UID                 string             `json:"uid"`
	ActiveHours         models.ActiveHours `json:"activeHours"`
	OffHoursScheduleUID *string            `json:"offHoursScheduleUid"`
	NextActiveAt        *time.Time         `json:"nextActiveAt"`
	CurrentlyOnCall     *struct {
		UID         string `json:"uid"`
		ScheduleUID string `json:"scheduleUid"`
	} `json:"currentlyOnCall"`
}

type slotJSON struct {
	UserUID     *string   `json:"userUid"`
	ScheduleUID *string   `json:"scheduleUid"`
	OverrideUID *string   `json:"overrideUid"`
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
}

// request sends a body and decodes the answer into out, when it is given.
func (h *handlerSetup) request(t *testing.T, method, path string, body any, status int, out any) string {
	t.Helper()

	rec := h.do(t, method, path, body)
	require.Equal(t, status, rec.Code, rec.Body.String())

	if out != nil {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out))
	}

	return rec.Body.String()
}

func draft(name string, users []string, extra map[string]any) map[string]any {
	body := map[string]any{
		"name": name, "timezone": "UTC", "rotationType": "daily", "handoffTime": "09:00",
		"startAt": time.Now().Add(-240 * time.Hour), "userUids": users,
	}
	for key, value := range extra {
		body[key] = value
	}

	return body
}

func TestHoursOverTheAPI(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	setup := newHandlerSetup(t)
	nights := setup.acme.schedule
	users := []string{newTestUser(t, setup.dbSvc, setup.acme.org.UID, "office").UID}

	// Without hours, nothing changes but the two null fields.
	var created scheduleJSON

	setup.request(t, http.MethodPost, schedulesPath, draft("Always", users, nil), http.StatusCreated, &created)
	r.Nil(created.ActiveHours)
	r.Nil(created.OffHoursScheduleUID)
	r.Nil(created.NextActiveAt)
	r.Equal(created.UID, created.CurrentlyOnCall.ScheduleUID)

	// Outside the hours, without a next schedule: nobody, until the opening.
	var office scheduleJSON

	setup.request(t, http.MethodPost, schedulesPath,
		draft("Office", users, map[string]any{"activeHours": farFromNow()}), http.StatusCreated, &office)
	r.Equal(farFromNow(), office.ActiveHours)
	r.Nil(office.CurrentlyOnCall)
	r.NotNil(office.NextActiveAt)
	r.True(office.NextActiveAt.After(time.Now()))

	officePath := schedulesPath + "/" + office.UID

	// With a next schedule, it answers, and the response names it.
	setup.request(t, http.MethodPatch, officePath,
		map[string]any{"offHoursScheduleUid": nights.UID}, http.StatusOK, &office)
	r.Equal(nights.UID, *office.OffHoursScheduleUID)
	r.Equal(farFromNow(), office.ActiveHours, "an absent field is left unchanged")
	r.Equal(setup.acme.user.UID, office.CurrentlyOnCall.UID)
	r.Equal(nights.UID, office.CurrentlyOnCall.ScheduleUID)

	var list struct {
		Data []scheduleJSON `json:"data"`
	}

	setup.request(t, http.MethodGet, schedulesPath, nil, http.StatusOK, &list)
	r.Len(list.Data, 3)

	// The next schedule cannot be deleted, and the answer names who needs it.
	refusal := setup.request(t, http.MethodDelete, schedulesPath+"/"+nights.UID, nil, http.StatusConflict, nil)
	r.Contains(refusal, "CONFLICT")
	r.Contains(refusal, "Office")

	// null on the next schedule keeps the hours.
	office = scheduleJSON{}
	setup.request(t, http.MethodPatch, officePath, map[string]any{"offHoursScheduleUid": nil}, http.StatusOK, &office)
	r.Nil(office.OffHoursScheduleUID)
	r.NotNil(office.ActiveHours)

	// null on the hours clears both.
	setup.request(t, http.MethodPatch, officePath,
		map[string]any{"offHoursScheduleUid": nights.UID}, http.StatusOK, nil)

	office = scheduleJSON{}
	setup.request(t, http.MethodPatch, officePath, map[string]any{"activeHours": nil}, http.StatusOK, &office)
	r.Nil(office.ActiveHours)
	r.Nil(office.OffHoursScheduleUID)
	r.NotNil(office.CurrentlyOnCall)

	setup.request(t, http.MethodDelete, schedulesPath+"/"+nights.UID, nil, http.StatusNoContent, nil)
}

func TestHoursRefusals(t *testing.T) {
	t.Parallel()

	setup := newHandlerSetup(t)
	schedulePath := schedulesPath + "/" + setup.acme.schedule.UID
	users := []string{setup.acme.user.UID}
	oneRange := func(days any, from, to string) []map[string]any {
		return []map[string]any{{"days": days, "from": from, "to": to}}
	}
	tooMany := make([]map[string]any, 0, 21)

	for range 21 {
		tooMany = append(tooMany, oneRange([]int{1}, "09:00", "10:00")...)
	}

	for name, tc := range map[string]struct {
		body   map[string]any
		reason string
	}{
		"no range":    {map[string]any{"activeHours": []any{}}, "ranges"},
		"21 ranges":   {map[string]any{"activeHours": tooMany}, "ranges"},
		"no day":      {map[string]any{"activeHours": oneRange([]int{}, "09:00", "18:00")}, "at least one day"},
		"bad day":     {map[string]any{"activeHours": oneRange([]int{7}, "09:00", "18:00")}, "between 0"},
		"bad time":    {map[string]any{"activeHours": oneRange([]int{1}, "9:00", "18:00")}, "HH:MM"},
		"no hours":    {map[string]any{"offHoursScheduleUid": setup.acme.schedule.UID}, "needs activeHours"},
		"unknown":     {map[string]any{"activeHours": officeHours(), "offHoursScheduleUid": "nope"}, "this organization"},
		"another org": {map[string]any{"activeHours": officeHours(), "offHoursScheduleUid": setup.other.schedule.UID}, "this organization"},
		"wrong type":  {map[string]any{"activeHours": "always"}, "Invalid JSON"},
	} {
		for method, path := range map[string]string{
			http.MethodPatch: schedulePath,
			http.MethodPost:  schedulesPath,
		} {
			body := tc.body
			if method == http.MethodPost {
				body = draft("Refused", users, tc.body)
			}

			answer := setup.request(t, method, path, body, http.StatusBadRequest, nil)
			require.Contains(t, answer, "VALIDATION_ERROR", name)
			require.Contains(t, answer, tc.reason, name)
		}
	}

	itself := setup.request(t, http.MethodPatch, schedulePath, map[string]any{
		"activeHours": officeHours(), "offHoursScheduleUid": setup.acme.schedule.UID,
	}, http.StatusBadRequest, nil)
	require.Contains(t, itself, "itself")
}

func TestHoursRefuseALoop(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	setup := newHandlerSetup(t)
	first := setup.acme.schedule
	users := []string{setup.acme.user.UID}

	var second, third scheduleJSON

	setup.request(t, http.MethodPost, schedulesPath, draft("Second", users, map[string]any{
		"activeHours": farFromNow(), "offHoursScheduleUid": first.UID,
	}), http.StatusCreated, &second)
	setup.request(t, http.MethodPost, schedulesPath, draft("Third", users, map[string]any{
		"activeHours": farFromNow(), "offHoursScheduleUid": second.UID,
	}), http.StatusCreated, &third)

	answer := setup.request(t, http.MethodPatch, schedulesPath+"/"+first.UID, map[string]any{
		"activeHours": farFromNow(), "offHoursScheduleUid": third.UID,
	}, http.StatusBadRequest, nil)
	r.Contains(answer, "loop")

	// Two saves that cross can still write one. The resolver goes round once and
	// says when one of them opens.
	r.NoError(setup.dbSvc.UpdateOnCallSchedule(t.Context(), first.UID, &models.OnCallScheduleUpdate{
		ActiveHours: farFromNow(), OffHoursScheduleUID: &third.UID,
	}))

	_, err := setup.svc.Resolve(t.Context(), first.UID, time.Now())

	var outside *oncall.OutsideHoursError

	r.ErrorAs(err, &outside)
	r.False(oncallschedules.IsLookupFailure(err), "an answer, not a failed read")
}

func TestPreviewOverTheAPI(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	setup := newHandlerSetup(t)
	nights := setup.acme.schedule
	office := newTestUser(t, setup.dbSvc, setup.acme.org.UID, "office")
	body := draft("Office", []string{office.UID}, map[string]any{
		"activeHours": officeHours(), "offHoursScheduleUid": nights.UID,
	})

	var preview struct {
		Data []slotJSON `json:"data"`
	}

	monday := "2027-03-01T00:00:00Z"
	body["startAt"] = "2027-02-01T00:00:00Z"
	path := schedulesPath + "/preview?days=1&from=" + monday

	setup.request(t, http.MethodPost, path, body, http.StatusOK, &preview)
	r.Equal(office.UID, *preview.Data[1].UserUID)
	r.Equal(nights.UID, *preview.Data[0].ScheduleUID)
	r.Equal(nights.UID, *preview.Data[2].ScheduleUID)

	schedules, err := setup.svc.ListSchedules(t.Context(), setup.acme.org.UID)
	r.NoError(err)
	r.Len(schedules, 1, "a preview writes nothing")

	// The same schedule once saved gives the same answer, with its overrides.
	var saved scheduleJSON

	setup.request(t, http.MethodPost, schedulesPath, body, http.StatusCreated, &saved)

	from, err := time.Parse(time.RFC3339, "2027-03-01T10:00:00Z")
	r.NoError(err)

	model, err := setup.svc.GetScheduleByUID(t.Context(), setup.acme.org.UID, saved.UID)
	r.NoError(err)

	override := addOverride(t, setup.svc, setup.acme.org, model, setup.acme.user, from, from.Add(time.Hour))

	var draftWithOverride, got struct {
		Data []slotJSON `json:"data"`
	}

	body["uid"] = saved.UID
	setup.request(t, http.MethodPost, path, body, http.StatusOK, &draftWithOverride)
	setup.request(t, http.MethodGet, schedulesPath+"/"+saved.UID+"/preview?days=1&from="+monday, nil, http.StatusOK, &got)
	r.Equal(got, draftWithOverride)

	overrides := 0

	for _, slot := range got.Data {
		if slot.OverrideUID != nil {
			r.Equal(override.UID, *slot.OverrideUID)
			r.Equal(setup.acme.user.UID, *slot.UserUID)

			overrides++
		}
	}

	r.Equal(1, overrides)

	// Without a next schedule, the hours without anybody are a slot without user.
	delete(body, "offHoursScheduleUid")

	got.Data = nil
	setup.request(t, http.MethodPost, path, body, http.StatusOK, &got)
	r.Nil(got.Data[0].UserUID)
	r.Nil(got.Data[0].ScheduleUID)

	setup.request(t, http.MethodPost, schedulesPath+"/preview?days=0", body, http.StatusBadRequest, nil)
	setup.request(t, http.MethodPost, schedulesPath+"/preview?from=x", body, http.StatusBadRequest, nil)
	setup.request(t, http.MethodGet, schedulesPath+"/"+saved.UID+"/preview?from=x", nil, http.StatusBadRequest, nil)
	setup.request(t, http.MethodPost, schedulesPath+"/preview", "x", http.StatusBadRequest, nil)
	setup.request(t, http.MethodPost, "/api/v1/orgs/nope/on-call-schedules/preview", body, http.StatusNotFound, nil)

	body["uid"] = setup.other.schedule.UID
	setup.request(t, http.MethodPost, path, body, http.StatusNotFound, nil)

	body["uid"] = ""
	body["activeHours"] = []any{}
	setup.request(t, http.MethodPost, path, body, http.StatusBadRequest, nil)

	body["activeHours"] = nil
	body["userUids"] = []string{}
	setup.request(t, http.MethodPost, path, body, http.StatusUnprocessableEntity, nil)
}

// The calendar and the page agree at every instant, over 60 days with a clock
// change, whatever the chain.
func TestPreviewEqualsResolve(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org := newTestService(t)
	users := make([]string, 0, 3)

	for _, name := range []string{"alice", "bob", "carol"} {
		users = append(users, newTestUser(t, dbSvc, org.UID, name).UID)
	}

	startAt := time.Date(2027, 1, 4, 8, 0, 0, 0, time.UTC)
	weekday := 2
	create := func(name, zone string, hours models.ActiveHours, next *string, weekly bool) *models.OnCallSchedule {
		input := &oncallschedules.CreateScheduleInput{
			OrganizationUID: org.UID, Name: name, Timezone: zone, RotationType: models.RotationTypeDaily,
			HandoffTime: "09:00", StartAt: startAt, UserUIDs: users, ActiveHours: hours, OffHoursScheduleUID: next,
		}
		if weekly {
			input.RotationType, input.HandoffWeekday = models.RotationTypeWeekly, &weekday
		}

		schedule, err := svc.CreateSchedule(t.Context(), input)
		r.NoError(err)

		return schedule
	}

	always := create("always", "Europe/Paris", nil, nil, true)
	sydney := create("sydney", "Australia/Sydney", models.ActiveHours{
		{Days: []int{0, 1, 2, 3, 4, 5, 6}, From: "22:00", To: "06:00"},
	}, &always.UID, false)
	office := create("office", "Europe/Paris", officeHours(), &sydney.UID, false)
	alone := create("alone", "Europe/Paris", models.ActiveHours{
		{Days: []int{0, 1, 2}, From: "22:00", To: "02:30"}, {Days: []int{6}, From: "02:30", To: "02:30"},
	}, nil, false)

	from := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)

	for _, schedule := range []*models.OnCallSchedule{always, sydney, office, alone} {
		carol, err := dbSvc.GetUser(t.Context(), users[2])
		r.NoError(err)
		addOverride(t, svc, org, schedule, carol, from.Add(50*time.Hour), from.Add(77*time.Hour+30*time.Minute))
	}

	for _, schedule := range []*models.OnCallSchedule{always, sydney, office, alone} {
		slots, err := svc.Preview(t.Context(), schedule.UID, from, 60*24*time.Hour)
		r.NoError(err)

		nobody := 0

		for i := range slots {
			slot := &slots[i]
			if slot.User == nil {
				nobody++
			}

			for _, at := range []time.Time{
				slot.From, slot.From.Add(slot.To.Sub(slot.From) / 2), slot.To.Add(-time.Second),
			} {
				answer, err := svc.Answer(t.Context(), schedule.UID, at)
				if slot.User == nil {
					var outside *oncall.OutsideHoursError

					r.ErrorAs(err, &outside, at)
					r.True(outside.NextActiveAt.Equal(slot.To) || i == len(slots)-1, at)

					continue
				}

				r.NoError(err, at)
				r.Equal(slot.User.UID, answer.User.UID, at)
				r.Equal(slot.Schedule.UID, answer.Schedule.UID, at)
				r.Equal(slot.Override == nil, answer.Override == nil, at)
			}
		}

		r.Equal(schedule == alone, nobody > 0, schedule.Name)
	}
}

// The feed has the night team, and no event for the hours without anybody.
func TestICalFeedFollowsTheChain(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org := newTestService(t)
	startAt := time.Now().Add(-240 * time.Hour)
	nights := newDailySchedule(t, svc, org, startAt, newTestUser(t, dbSvc, org.UID, "nightowl"))
	office := newDailySchedule(t, svc, org, startAt, newTestUser(t, dbSvc, org.UID, "daylight"))

	_, err := svc.UpdateSchedule(t.Context(), org.UID, office.UID, &oncallschedules.UpdateScheduleInput{
		ActiveHours: officeHours(),
	})
	r.NoError(err)

	feed := fetchFeed(t, svc, dbSvc, org, office.UID)
	r.Contains(feed, "SUMMARY:daylight")
	r.NotContains(feed, "nightowl")

	_, err = svc.UpdateSchedule(t.Context(), org.UID, office.UID, &oncallschedules.UpdateScheduleInput{
		OffHoursScheduleUID: &nights.UID,
	})
	r.NoError(err)
	r.Contains(fetchFeed(t, svc, dbSvc, org, office.UID), "SUMMARY:nightowl")
}

var errRead = errors.New("read failed")

// failingDB fails one read, on one schedule when uid is set.
type failingDB struct {
	db.Service

	method string
	uid    string
}

func (f *failingDB) GetOnCallSchedule(ctx context.Context, orgUID, uid string) (*models.OnCallSchedule, error) {
	if f.method == "schedule" && f.uid == uid {
		return nil, errRead
	}

	return f.Service.GetOnCallSchedule(ctx, orgUID, uid)
}

func (f *failingDB) ListOnCallSchedules(ctx context.Context, orgUID string) ([]*models.OnCallSchedule, error) {
	if f.method == "list" {
		return nil, errRead
	}

	return f.Service.ListOnCallSchedules(ctx, orgUID)
}

func (f *failingDB) ListOnCallScheduleUsers(ctx context.Context, uid string) ([]*models.OnCallScheduleUser, error) {
	if f.method == "roster" && f.uid == uid {
		return nil, errRead
	}

	return f.Service.ListOnCallScheduleUsers(ctx, uid)
}

func (f *failingDB) ListOnCallScheduleOverrides(
	ctx context.Context, uid string, from, until *time.Time,
) ([]*models.OnCallScheduleOverride, error) {
	if f.method == "overrides" && f.uid == uid {
		return nil, errRead
	}

	return f.Service.ListOnCallScheduleOverrides(ctx, uid, from, until)
}

func (f *failingDB) GetUser(ctx context.Context, uid string) (*models.User, error) {
	if f.method == "user" && f.uid == uid {
		return nil, errRead
	}

	return f.Service.GetUser(ctx, uid)
}

// A read that fails anywhere along the chain is a failure to retry, never
// "nobody is on call".
func TestFailedReadsAreLookupFailures(t *testing.T) {
	t.Parallel()

	svc, dbSvc, org := newTestService(t)
	startAt := time.Date(2027, 1, 4, 8, 0, 0, 0, time.UTC)
	night, cover := newTestUser(t, dbSvc, org.UID, "night"), newTestUser(t, dbSvc, org.UID, "cover")
	nights := newDailySchedule(t, svc, org, startAt, night)
	office := newDailySchedule(t, svc, org, startAt, newTestUser(t, dbSvc, org.UID, "office"))
	addOverride(t, svc, org, nights, cover, startAt, startAt.Add(24*time.Hour))

	_, err := svc.UpdateSchedule(t.Context(), org.UID, office.UID, &oncallschedules.UpdateScheduleInput{
		ActiveHours: officeHours(), OffHoursScheduleUID: &nights.UID,
	})
	require.NoError(t, err)

	for _, failing := range []*failingDB{
		{method: "schedule", uid: office.UID},
		{method: "schedule", uid: nights.UID},
		{method: "roster", uid: nights.UID},
		{method: "overrides", uid: nights.UID},
		{method: "user", uid: night.UID},
		{method: "user", uid: cover.UID},
	} {
		failing.Service = dbSvc
		broken := oncallschedules.NewService(failing)
		name := failing.method + " " + failing.uid

		_, err := broken.Resolve(t.Context(), office.UID, startAt.Add(15*time.Hour))
		require.ErrorIs(t, err, errRead, name)
		require.True(t, oncallschedules.IsLookupFailure(err), name)

		_, err = broken.Preview(t.Context(), office.UID, startAt, 24*time.Hour)
		require.ErrorIs(t, err, errRead, name)
	}

	broken := oncallschedules.NewService(&failingDB{Service: dbSvc, method: "list"})
	require.ErrorIs(t, broken.DeleteSchedule(t.Context(), org.UID, nights.UID), errRead)

	broken = oncallschedules.NewService(&failingDB{Service: dbSvc, method: "schedule", uid: nights.UID})
	_, err = broken.UpdateSchedule(t.Context(), org.UID, office.UID, &oncallschedules.UpdateScheduleInput{
		OffHoursScheduleUID: &nights.UID,
	})
	require.ErrorIs(t, err, errRead)

	// A next schedule deleted behind our back: a failure to page, not a wait.
	require.NoError(t, dbSvc.DeleteOnCallSchedule(t.Context(), nights.UID))
	_, err = svc.Resolve(t.Context(), office.UID, startAt.Add(15*time.Hour))
	require.ErrorIs(t, err, oncallschedules.ErrScheduleNotFound)
}
