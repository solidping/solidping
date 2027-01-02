package oncallschedules_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/oncallschedules"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

func newDailySchedule(
	t *testing.T, svc *oncallschedules.Service, org *models.Organization, startAt time.Time, users ...*models.User,
) *models.OnCallSchedule {
	t.Helper()

	uids := make([]string, 0, len(users))
	for _, user := range users {
		uids = append(uids, user.UID)
	}

	schedule, err := svc.CreateSchedule(t.Context(), &oncallschedules.CreateScheduleInput{
		OrganizationUID: org.UID,
		Name:            "Primary",
		Timezone:        "Europe/Paris",
		RotationType:    models.RotationTypeDaily,
		HandoffTime:     "09:00",
		StartAt:         startAt,
		UserUIDs:        uids,
	})
	require.NoError(t, err)

	return schedule
}

func addOverride(
	t *testing.T, svc *oncallschedules.Service, org *models.Organization,
	schedule *models.OnCallSchedule, user *models.User, from, until time.Time,
) *models.OnCallScheduleOverride {
	t.Helper()

	override, err := svc.CreateOverride(t.Context(), &oncallschedules.CreateOverrideInput{
		OrganizationUID: org.UID, ScheduleUID: schedule.UID, UserUID: user.UID, StartAt: from, EndAt: until,
	})
	require.NoError(t, err)

	return override
}

// requirePreviewEqualsResolve compares each slot with the page that would be
// sent at its start, its middle and its last second.
func requirePreviewEqualsResolve(
	t *testing.T, svc *oncallschedules.Service, scheduleUID string, from time.Time, window time.Duration,
) int {
	t.Helper()

	r := require.New(t)
	slots, err := svc.Preview(t.Context(), scheduleUID, from, window)
	r.NoError(err)
	r.NotEmpty(slots)

	for i := range slots {
		slot := &slots[i]
		for _, at := range []time.Time{
			slot.From, slot.From.Add(slot.To.Sub(slot.From) / 2), slot.To.Add(-time.Second),
		} {
			user, err := svc.Resolve(t.Context(), scheduleUID, at)
			r.NoError(err, at)
			r.Equal(user.UID, slot.User.UID, at)
		}

		if i > 0 {
			r.True(slots[i-1].To.Equal(slot.From), "no hole between two slots")
		}
	}

	return len(slots)
}

func TestPreviewAppliesOverrides(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org := newTestService(t)
	alice := newTestUser(t, dbSvc, org.UID, "alice")
	bob := newTestUser(t, dbSvc, org.UID, "bob")

	startAt := time.Date(2026, 5, 4, 7, 0, 0, 0, time.UTC) // 09:00 in Paris
	schedule := newDailySchedule(t, svc, org, startAt, alice)
	override := addOverride(t, svc, org, schedule, bob, startAt.Add(3*time.Hour), startAt.Add(5*time.Hour))

	slots, err := svc.Preview(t.Context(), schedule.UID, startAt, 48*time.Hour)
	r.NoError(err)
	r.Len(slots, 4)
	r.Equal(alice.UID, slots[0].User.UID)
	r.Equal(bob.UID, slots[1].User.UID)
	r.Equal(override.UID, slots[1].Override.UID)
	r.True(slots[1].From.Equal(override.StartAt))
	r.True(slots[1].To.Equal(override.EndAt))
	r.Equal(alice.UID, slots[2].User.UID)
	r.Nil(slots[2].Override)
	r.Equal(alice.UID, slots[3].User.UID, "a handoff to the same person keeps its slot")

	requirePreviewEqualsResolve(t, svc, schedule.UID, startAt, 48*time.Hour)
}

func TestDeletedUsersAreNeitherPagedNorShown(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org := newTestService(t)
	alice := newTestUser(t, dbSvc, org.UID, "alice")
	bob := newTestUser(t, dbSvc, org.UID, "bob")
	carol := newTestUser(t, dbSvc, org.UID, "carol")

	startAt := time.Date(2026, 5, 4, 7, 0, 0, 0, time.UTC)
	schedule := newDailySchedule(t, svc, org, startAt, alice, bob)
	addOverride(t, svc, org, schedule, carol, startAt, startAt.Add(72*time.Hour))

	// Control: the override applies as long as its user exists.
	user, err := svc.Resolve(t.Context(), schedule.UID, startAt.Add(time.Hour))
	r.NoError(err)
	r.Equal(carol.UID, user.UID)

	r.NoError(dbSvc.DeleteUser(t.Context(), carol.UID))
	r.NoError(dbSvc.DeleteUser(t.Context(), alice.UID))

	slots, err := svc.Preview(t.Context(), schedule.UID, startAt, 72*time.Hour)
	r.NoError(err)

	for i := range slots {
		r.Equal(bob.UID, slots[i].User.UID)
	}

	requirePreviewEqualsResolve(t, svc, schedule.UID, startAt, 72*time.Hour)

	r.NoError(dbSvc.DeleteUser(t.Context(), bob.UID))

	_, err = svc.Preview(t.Context(), schedule.UID, startAt, 72*time.Hour)
	r.ErrorIs(err, oncallschedules.ErrScheduleHasNoUsers)
	_, err = svc.Resolve(t.Context(), schedule.UID, startAt)
	r.ErrorIs(err, oncallschedules.ErrScheduleHasNoUsers)
}

func fetchFeed(
	t *testing.T, svc *oncallschedules.Service, dbSvc db.Service, org *models.Organization, scheduleUID string,
) string {
	t.Helper()

	r := require.New(t)
	secret, err := svc.EnableICalFeed(t.Context(), org.UID, scheduleUID)
	r.NoError(err)

	router := httpx.New()
	router.GET("/feeds/:secret/feed.ics", oncallschedules.NewHandler(svc, dbSvc, &config.Config{}).ServeICalFeed)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequestWithContext(
		t.Context(), http.MethodGet, "/feeds/"+secret+"/feed.ics", http.NoBody))
	r.Equal(http.StatusOK, rec.Code, rec.Body.String())

	return strings.ReplaceAll(rec.Body.String(), "\r\n", "\n")
}

func TestICalFeedShowsOverridesAndKeepsItsUIDs(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org := newTestService(t)
	alice := newTestUser(t, dbSvc, org.UID, "alice")
	bob := newTestUser(t, dbSvc, org.UID, "bob")
	bob.Name = ""
	_, err := dbSvc.DB().NewUpdate().Model(bob).Column("name").WherePK().Exec(t.Context())
	r.NoError(err)

	today := time.Now().UTC().Truncate(24 * time.Hour)
	startAt := today.Add(-48 * time.Hour)
	schedule := newDailySchedule(t, svc, org, startAt, alice)

	feed := fetchFeed(t, svc, dbSvc, org, schedule.UID)
	r.Contains(feed, "SUMMARY:alice — on-call")
	r.NotContains(feed, bob.UID)

	// The UID of a slot is the schedule and the time it starts.
	slots, err := svc.Preview(t.Context(), schedule.UID, startAt, 24*time.Hour*10)
	r.NoError(err)

	for i := range slots {
		r.Contains(feed, "UID:"+schedule.UID+"-"+strconv.FormatInt(slots[i].From.Unix(), 10)+"@solidping")
	}

	addOverride(t, svc, org, schedule, bob, today.Add(72*time.Hour), today.Add(74*time.Hour))
	r.Contains(fetchFeed(t, svc, dbSvc, org, schedule.UID), "SUMMARY:"+bob.UID, "without a name, the UID")
}
