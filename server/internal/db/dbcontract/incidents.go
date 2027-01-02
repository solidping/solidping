package dbcontract

import (
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// runQuietIncidents checks the quiet flag (spec 2026-12-27-01): it is stored,
// the two list filters split on it, and the setting of the check round-trips.
func runQuietIncidents(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	org := models.NewOrganization("quiet-incidents-org", "Quiet Incidents Org")
	must.NoError(svc.CreateOrganization(ctx, org))

	check := models.NewCheck(org.UID, "quiet-check", "http")
	must.NoError(svc.CreateCheck(ctx, check))

	setting := true
	must.NoError(svc.UpdateCheck(ctx, check.UID, &models.CheckUpdate{QuietIncidents: &setting}))

	stored, err := svc.GetCheck(ctx, org.UID, check.UID)
	must.NoError(err)
	must.True(stored.QuietIncidents)

	listed := models.NewIncident(org.UID, check.UID, time.Now().Add(-time.Hour), "listed")
	must.NoError(svc.CreateIncident(ctx, listed))

	resolved := models.IncidentStateResolved
	must.NoError(svc.UpdateIncident(ctx, listed.UID, &models.IncidentUpdate{State: &resolved}))

	quiet := models.NewIncident(org.UID, check.UID, time.Now(), "quiet")
	quiet.Quiet = true
	must.NoError(svc.CreateIncident(ctx, quiet))

	got, err := svc.GetIncident(ctx, org.UID, quiet.UID)
	must.NoError(err)
	must.True(got.Quiet)

	cases := []struct {
		name      string
		hideQuiet bool
		quietOnly bool
		want      []string
	}{
		{"every incident", false, false, []string{quiet.UID, listed.UID}},
		{"without the quiet ones", true, false, []string{listed.UID}},
		{"the quiet ones", false, true, []string{quiet.UID}},
	}

	for i := range cases {
		tcase := &cases[i]
		rows, _, listErr := svc.ListIncidents(ctx, &models.ListIncidentsFilter{
			OrganizationUID: org.UID, HideQuiet: tcase.hideQuiet, QuietOnly: tcase.quietOnly, Limit: 10,
		})
		must.NoError(listErr, tcase.name)

		uids := make([]string, len(rows))
		for j := range rows {
			uids[j] = rows[j].UID
		}

		must.Equal(tcase.want, uids, tcase.name)
	}
}

func runIncidentMembers(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	check := models.NewCheck(fix.org.UID, "incident-check", "http")
	member := models.NewCheck(fix.org.UID, "incident-member", "http")
	must.NoError(svc.CreateCheck(ctx, check))
	must.NoError(svc.CreateCheck(ctx, member))

	incident := models.NewIncident(fix.org.UID, check.UID, time.Now(), "contract incident")
	must.NoError(svc.CreateIncident(ctx, incident))

	got, err := svc.GetIncidentAny(ctx, incident.UID)
	must.NoError(err)
	must.Equal(incident.UID, got.UID)

	now := time.Now()
	row := &models.IncidentMemberCheck{
		IncidentUID: incident.UID, CheckUID: member.UID,
		JoinedAt: now, FirstFailureAt: now, LastFailureAt: now,
		FailureCount: 1, CurrentlyFailing: true,
	}
	must.NoError(svc.UpsertIncidentMemberCheck(ctx, row))

	one, err := svc.GetIncidentMemberCheck(ctx, incident.UID, member.UID)
	must.NoError(err)
	must.Equal(1, one.FailureCount)
	must.True(one.CurrentlyFailing)

	count := 4
	notFailing := false
	recovered := time.Now()
	must.NoError(svc.UpdateIncidentMemberCheck(ctx, incident.UID, member.UID, &models.IncidentMemberUpdate{
		FailureCount: &count, CurrentlyFailing: &notFailing, LastRecoveryAt: &recovered,
	}))

	byUIDs, err := svc.ListIncidentMemberChecksByIncidentUIDs(ctx, []string{incident.UID})
	must.NoError(err)
	must.Len(byUIDs[incident.UID], 1)
	must.Equal(4, byUIDs[incident.UID][0].FailureCount)
	must.False(byUIDs[incident.UID][0].CurrentlyFailing)

	incidentSnooze(t, fix, incident)
}

func incidentSnooze(t *testing.T, fix *fixture, incident *models.Incident) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	// A snooze in the past is reported as expired.
	snoozedUntil := time.Now().Add(-time.Minute)
	must.NoError(svc.UpdateIncident(ctx, incident.UID, &models.IncidentUpdate{SnoozedUntil: &snoozedUntil}))

	expired, err := svc.ListExpiredSnoozedIncidents(ctx, time.Now())
	must.NoError(err)

	found := false

	for _, inc := range expired {
		if inc.UID == incident.UID {
			found = true
		}
	}

	must.True(found, "the snoozed incident is listed once its snooze has passed")

	incidentSnoozeOrgDeleted(t, fix)
}

// An expired snooze of a deleted organization's incident is not swept: waking
// it up would schedule a reminder that notifies.
func incidentSnoozeOrgDeleted(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	gone := models.NewOrganization("snooze-gone-org", "Snooze Gone Org")
	must.NoError(svc.CreateOrganization(ctx, gone))

	check := models.NewCheck(gone.UID, "snooze-gone-check", "http")
	must.NoError(svc.CreateCheck(ctx, check))

	incident := models.NewIncident(gone.UID, check.UID, time.Now(), "orphan incident")
	must.NoError(svc.CreateIncident(ctx, incident))

	snoozedUntil := time.Now().Add(-time.Minute)
	must.NoError(svc.UpdateIncident(ctx, incident.UID, &models.IncidentUpdate{SnoozedUntil: &snoozedUntil}))

	listed := func() bool {
		expired, err := svc.ListExpiredSnoozedIncidents(ctx, time.Now())
		must.NoError(err)

		for _, inc := range expired {
			if inc.UID == incident.UID {
				return true
			}
		}

		return false
	}

	must.True(listed(), "listed while the org is live")
	must.NoError(svc.DeleteOrganization(ctx, gone.UID))
	must.False(listed(), "a deleted org's snoozed incident is not swept")
}

func runEventsAndLabels(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	old := models.NewEvent(fix.org.UID, models.EventTypeCheckCreated, models.ActorTypeSystem)
	old.CreatedAt = time.Now().Add(-48 * time.Hour)
	recent := models.NewEvent(fix.org.UID, models.EventTypeCheckUpdated, models.ActorTypeSystem)
	must.NoError(svc.CreateEvent(ctx, old))
	must.NoError(svc.CreateEvent(ctx, recent))

	must.NoError(svc.UpdateEventPayload(ctx, recent.UID, models.JSONMap{"target_name": "renamed"}))

	deleted, err := svc.DeleteEventsBefore(ctx, time.Now().Add(-24*time.Hour), 100)
	must.NoError(err)
	must.Equal(int64(1), deleted)

	events, err := svc.ListEvents(ctx, &models.ListEventsFilter{OrganizationUID: fix.org.UID})
	must.NoError(err)
	must.Len(events, 1)
	must.Equal(recent.UID, events[0].UID)

	// Labels: suggestions over keys and values.
	env, err := svc.GetOrCreateLabel(ctx, fix.org.UID, "env", "prod")
	must.NoError(err)

	envStaging, err := svc.GetOrCreateLabel(ctx, fix.org.UID, "env", "staging")
	must.NoError(err)

	must.NoError(svc.SetCheckLabels(ctx, fix.check.UID, []string{env.UID, envStaging.UID}))

	keys, err := svc.ListDistinctLabelKeys(ctx, fix.org.UID, "en", 10, nil)
	must.NoError(err)
	must.NotEmpty(keys)

	values, err := svc.ListDistinctLabelValues(ctx, fix.org.UID, "env", "st", 10, nil)
	must.NoError(err)
	must.Len(values, 1)

	noMatch, err := svc.ListDistinctLabelKeys(ctx, fix.org.UID, "zzz", 10, nil)
	must.NoError(err)
	must.Empty(noMatch)
}

func runBulkResults(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	check := models.NewCheck(fix.org.UID, "bulk-results", "http")
	must.NoError(svc.CreateCheck(ctx, check))

	results := make([]*models.Result, 0, 5)
	for i := range 5 {
		res := models.NewResult(fix.org.UID, check.UID, models.ResultStatusUp, float32(i+1))
		res.PeriodStart = time.Now().Add(-time.Duration(i) * time.Minute)
		results = append(results, res)
	}

	must.NoError(svc.CreateResults(ctx, results))

	listed, err := svc.ListResults(ctx, &models.ListResultsFilter{
		OrganizationUID: fix.org.UID, CheckUIDs: []string{check.UID},
		Statuses: []int{int(models.ResultStatusUp)},
	})
	must.NoError(err)
	must.Len(listed.Results, 5)
}

// runAlertIncidents pins the incidents of an alert source (spec 2027-01-02-02):
// one open incident per alert, an update that only reaches an open one, and the
// filter of the list.
func runAlertIncidents(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc
	org, sources := addAlertSources(t, svc, "alert-incidents-org")
	first, second := sources[0], sources[1]

	const key = "disk"

	open := func(source *models.Integration) (*models.Incident, error) {
		alertKey := key
		incident := models.NewIncident(org.UID, "", time.Now(), key)
		incident.Source = models.IncidentSourceDeclared
		incident.IntegrationUID, incident.AlertKey = &source.UID, &alertKey

		return incident, svc.CreateIncident(ctx, incident)
	}

	_, err := svc.FindActiveAlertIncident(ctx, first.UID, key)
	must.ErrorIs(err, sql.ErrNoRows)

	disk, err := open(first)
	must.NoError(err)

	_, err = open(first)
	must.True(db.IsUniqueViolation(err), "one open incident per alert, got %v", err)

	_, err = open(second)
	must.NoError(err, "the key belongs to its source")

	found, err := svc.FindActiveAlertIncident(ctx, first.UID, key)
	must.NoError(err)
	must.Equal(disk.UID, found.UID)
	must.Equal(first.UID, *found.IntegrationUID)
	must.Equal(key, *found.AlertKey)

	resolved := models.IncidentStateResolved
	closed, err := svc.UpdateActiveIncident(ctx, disk.UID, &models.IncidentUpdate{State: &resolved})
	must.NoError(err)
	must.True(closed)

	closed, err = svc.UpdateActiveIncident(ctx, disk.UID, &models.IncidentUpdate{State: &resolved})
	must.NoError(err)
	must.False(closed, "the second end closes nothing")

	again, err := open(first)
	must.NoError(err, "a closed alert can open again")

	listed, total, err := svc.ListIncidents(ctx, &models.ListIncidentsFilter{
		OrganizationUID: org.UID, IntegrationUID: first.UID,
	})
	must.NoError(err)
	must.EqualValues(2, total)
	must.ElementsMatch([]string{disk.UID, again.UID}, []string{listed[0].UID, listed[1].UID})
}

func addAlertSources(t *testing.T, svc db.Service, slug string) (*models.Organization, []*models.Integration) {
	t.Helper()

	org := models.NewOrganization(slug, "Acme")
	require.NoError(t, svc.CreateOrganization(t.Context(), org))

	sources := make([]*models.Integration, 0, 2)

	for _, name := range []string{"first", "second"} {
		source := models.NewIntegration(org.UID, models.ConnectionTypeAlerts, name)
		require.NoError(t, svc.CreateChannel(t.Context(), source))

		sources = append(sources, source)
	}

	return org, sources
}

// runDeletedAlertSources: the source of an old incident is still named once
// deleted, and only in its own organization.
func runDeletedAlertSources(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc
	org, sources := addAlertSources(t, svc, "deleted-sources-org")
	uids := []string{sources[0].UID, sources[1].UID, uuid.NewString()}

	must.NoError(svc.DeleteChannel(ctx, sources[0].UID))

	found, err := svc.ListChannelsByUIDsIncludingDeleted(ctx, org.UID, uids)
	must.NoError(err)
	must.Len(found, 2)

	found, err = svc.ListChannelsByUIDsIncludingDeleted(ctx, org.UID, nil)
	must.NoError(err)
	must.Empty(found)

	found, err = svc.ListChannelsByUIDsIncludingDeleted(ctx, uuid.NewString(), uids)
	must.NoError(err)
	must.Empty(found)
}
