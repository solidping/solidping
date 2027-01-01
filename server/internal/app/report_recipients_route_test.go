package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/reportschedules"
	"github.com/fclairamb/solidping/server/internal/i18n/recipient"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobtypes"
	"github.com/fclairamb/solidping/server/internal/uptimereport"
)

const (
	reportRecipientOne = "first-customer@acme.example"
	reportRecipientTwo = "second-customer@acme.example"
	// reportRecipientMarker is in both addresses, whatever the encoding of "@".
	reportRecipientMarker = "customer"
)

func newReportRecipientsEnv(t *testing.T) (*membersRouteEnv, *models.ReportSchedule) {
	t.Helper()

	env := newMembersRouteEnv(t)

	row := models.NewReportSchedule(env.orgUID, "Monthly digest", models.ReportFrequencyMonthly)
	row.Recipients = []string{reportRecipientOne, reportRecipientTwo}
	require.NoError(t, env.server.dbService.CreateReportSchedule(t.Context(), row))

	return env, row
}

// readSchedules answers the list and the single schedule, with their bodies.
func (e *membersRouteEnv) readSchedules(token, uid string) ([]reportschedules.Response, string) {
	e.t.Helper()
	r := require.New(e.t)

	path := "/api/v1/orgs/" + e.orgSlug + "/report-schedules"

	var list struct {
		Data []reportschedules.Response `json:"data"`
	}

	status, _, listBody := e.getJSON(path, token, &list)
	r.Equal(http.StatusOK, status, listBody)
	r.Len(list.Data, 1)

	var single reportschedules.Response

	status, _, singleBody := e.getJSON(path+"/"+uid, token, &single)
	r.Equal(http.StatusOK, status, singleBody)

	return []reportschedules.Response{list.Data[0], single}, listBody + singleBody
}

func (e *membersRouteEnv) requireRecipientsHidden(token, uid string) {
	e.t.Helper()

	rows, body := e.readSchedules(token, uid)
	require.NotContains(e.t, body, reportRecipientMarker)
	require.NotContains(e.t, body, `"recipients":null`)

	for _, row := range rows {
		require.Empty(e.t, row.Recipients)
		require.Equal(e.t, 2, row.RecipientCount)
	}
}

func (e *membersRouteEnv) requireRecipientsShown(token, uid string) {
	e.t.Helper()

	rows, _ := e.readSchedules(token, uid)
	for _, row := range rows {
		require.Equal(e.t, []string{reportRecipientOne, reportRecipientTwo}, row.Recipients)
		require.Equal(e.t, 2, row.RecipientCount)
	}
}

// TestReportRecipientsHiddenFromViewers pins spec 2027-01-01-05: the addresses
// of a report schedule are only for the members who can edit it.
func TestReportRecipientsHiddenFromViewers(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, row := newReportRecipientsEnv(t)
	viewer := env.jwts[models.MemberRoleViewer]

	env.requireRecipientsHidden(viewer, row.UID)

	status, code, viewerPAT := env.createPAT(viewer, nil)
	r.Equal(http.StatusCreated, status, code)
	env.requireRecipientsHidden(viewerPAT, row.UID)

	for _, role := range []models.MemberRole{models.MemberRoleUser, models.MemberRoleAdmin, models.MemberRoleOwner} {
		env.requireRecipientsShown(env.jwts[role], row.UID)
	}

	env.requireRecipientsShown(env.superAdminToken(t), row.UID)
}

// TestReportRecipientsFollowTheLiveRole: the role claim of a token says
// nothing, the membership of this request decides.
func TestReportRecipientsFollowTheLiveRole(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, row := newReportRecipientsEnv(t)
	token := env.jwts[models.MemberRoleUser]

	status, code, pat := env.createPAT(token, nil)
	r.Equal(http.StatusCreated, status, code)

	env.requireRecipientsShown(token, row.UID)
	env.requireRecipientsShown(pat, row.UID)

	viewer := models.MemberRoleViewer
	r.NoError(env.server.dbService.UpdateOrganizationMember(
		t.Context(), env.uids[models.MemberRoleUser], models.OrganizationMemberUpdate{Role: &viewer}))

	env.requireRecipientsHidden(token, row.UID)
	env.requireRecipientsHidden(pat, row.UID)
}

// TestReportRecipientsHiddenInJobs: the jobs that mail a report carry its
// addresses, and any member may list the jobs of the organization.
func TestReportRecipientsHiddenInJobs(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	env, row := newReportRecipientsEnv(t)

	r.NoError(jobtypes.EnqueueUptimeReportEmail(ctx, env.server.services, env.orgUID, reportRecipientOne,
		recipient.Hint{}, &uptimereport.Data{},
		"https://acme.example/unsubscribe?email="+url.QueryEscape(reportRecipientOne)))

	enqueuer := &reportTestSendEnqueuer{services: env.server.services}
	_, err := enqueuer.EnqueueTestSend(ctx, env.orgUID, row.UID, reportRecipientTwo, recipient.Hint{}, time.Now())
	r.NoError(err)

	sleep, err := env.server.services.Jobs.CreateJob(
		ctx, env.orgUID, string(jobdef.JobTypeSleep), json.RawMessage(`{"seconds":7}`), nil)
	r.NoError(err)

	jobsPath := "/api/v1/orgs/" + env.orgSlug + "/jobs"

	// read answers every job of the list, each also read alone.
	read := func(token string) (map[string]models.Job, string) {
		var list struct {
			Data []models.Job `json:"data"`
		}

		status, _, body := env.getJSON(jobsPath, token, &list)
		r.Equal(http.StatusOK, status, body)

		byType := make(map[string]models.Job, len(list.Data))
		bodies := make([]string, 0, 1+len(list.Data))
		bodies = append(bodies, body)

		for i := range list.Data {
			byType[list.Data[i].Type] = list.Data[i]

			single, _, singleBody := env.getJSON(jobsPath+"/"+list.Data[i].UID, token, nil)
			r.Equal(http.StatusOK, single, singleBody)

			bodies = append(bodies, singleBody)
		}

		return byType, strings.Join(bodies, "")
	}

	byType, body := read(env.jwts[models.MemberRoleViewer])
	r.NotContains(body, reportRecipientMarker)
	r.Empty(byType[string(jobdef.JobTypeEmail)].Config)
	r.Empty(byType[string(jobdef.JobTypeReportTestSend)].Config)
	r.NotEmpty(byType[string(jobdef.JobTypeEmail)].UID, "the job itself stays listed")
	r.NotEmpty(byType[string(jobdef.JobTypeReportTestSend)].UID, "the job itself stays listed")
	r.Equal(sleep.UID, byType[string(jobdef.JobTypeSleep)].UID)
	r.NotEmpty(byType[string(jobdef.JobTypeSleep)].Config, "other jobs are untouched")

	_, body = read(env.jwts[models.MemberRoleUser])
	r.Contains(body, reportRecipientOne)
	r.Contains(body, reportRecipientTwo)
}
