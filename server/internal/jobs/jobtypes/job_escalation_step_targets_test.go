package jobtypes

import (
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/notifier"
)

func escalatedPayload(
	t *testing.T, env *phoneTestEnv, run *EscalationStepJobRun,
	targets []*models.EscalationPolicyTarget, filter map[string]bool,
) models.JSONMap {
	t.Helper()
	ctx := t.Context()

	env.jctx.Services.Jobs = jobsvc.NewService(env.db.DB(), env.db, notifier.NewLocalEventNotifier(), nil)

	policy := models.NewEscalationPolicy(env.org.UID, "Night Ops")
	step := models.NewEscalationPolicyStep(policy.UID, 1, 0)

	stats := run.fanOutWithSeverity(ctx, env.jctx, slog.Default(), env.incident, targets, filter)
	run.emitEscalatedEvent(ctx, env.jctx, slog.Default(), env.incident, policy, step, len(targets), stats)

	uid := env.incident.UID
	events, err := env.db.ListEvents(ctx, &models.ListEventsFilter{
		OrganizationUID: env.org.UID, IncidentUID: &uid,
		EventTypes: []models.EventType{models.EventTypeIncidentEscalated},
	})
	require.NoError(t, err)
	require.Len(t, events, 1)

	return events[0].Payload
}

func TestEscalatedEvent_NamesPagedTargets(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := setupPhoneEnv(t, false, "")
	user := seedEscalationUser(t, env, "ana@acme.com", "en", "UTC")

	integ := models.NewIntegration(env.org.UID, models.ConnectionTypeEmail, "Ops Mail")
	integ.Enabled = true
	r.NoError(env.db.CreateChannel(t.Context(), integ))

	targets := []*models.EscalationPolicyTarget{
		{UID: "t1", TargetType: models.EscalationTargetConnection, TargetUID: &integ.UID},
		{UID: "t2", TargetType: models.EscalationTargetUser, TargetUID: &user.UID},
	}
	p := escalatedPayload(t, env, newRun(), targets, nil)

	r.Equal("Night Ops", p["policy_name"])
	r.Equal("API health", p["check_name"])
	got, ok := p["targets"].([]any)
	r.True(ok)
	r.Len(got, 2)
	first, _ := got[0].(map[string]any)
	r.Equal("integration", first["type"])
	r.Equal(integ.UID, first["uid"])
	r.Equal("Ops Mail", first["name"])
	second, _ := got[1].(map[string]any)
	r.Equal("user", second["type"])
	r.Equal(user.UID, second["uid"])
}

func TestEscalatedEvent_SkippedIntegrationNotListed(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := setupPhoneEnv(t, false, "")
	user := seedEscalationUser(t, env, "ana@acme.com", "en", "UTC")

	integ := models.NewIntegration(env.org.UID, models.ConnectionTypeEmail, "Ops Mail")
	integ.Enabled = true
	r.NoError(env.db.CreateChannel(t.Context(), integ))

	targets := []*models.EscalationPolicyTarget{
		{UID: "t1", TargetType: models.EscalationTargetConnection, TargetUID: &integ.UID},
		{UID: "t2", TargetType: models.EscalationTargetUser, TargetUID: &user.UID},
	}
	// Severity allows only sms: the email integration is filtered out.
	p := escalatedPayload(t, env, newRun(), targets, map[string]bool{"sms": true})

	got, ok := p["targets"].([]any)
	r.True(ok)
	r.Len(got, 1)
	only, _ := got[0].(map[string]any)
	r.Equal("user", only["type"])
	r.EqualValues(1, p["skipped"])
}

func joinOrg(t *testing.T, dbSvc db.Service, orgUID string, user *models.User, role models.MemberRole) {
	t.Helper()

	require.NoError(t, dbSvc.CreateOrganizationMember(t.Context(), models.NewOrganizationMember(orgUID, user.UID, role)))
}

// seedSchedule stores a schedule of the organization. Who it puts on call is
// up to registerOnCall.
func seedSchedule(t *testing.T, dbSvc db.Service, orgUID, name string) *models.OnCallSchedule {
	t.Helper()

	schedule := models.NewOnCallSchedule(orgUID, name, "UTC", models.RotationTypeDaily)
	require.NoError(t, dbSvc.CreateOnCallSchedule(t.Context(), schedule))

	return schedule
}

func setRole(t *testing.T, env *phoneTestEnv, user *models.User, role models.MemberRole) {
	t.Helper()

	member, err := env.db.GetMemberByUserAndOrg(t.Context(), user.UID, env.org.UID)
	require.NoError(t, err)
	require.NoError(t, env.db.UpdateOrganizationMember(t.Context(), member.UID,
		models.OrganizationMemberUpdate{Role: &role}))
}

// leaveOrg ends the user's membership.
func leaveOrg(t *testing.T, env *phoneTestEnv, user *models.User) {
	t.Helper()

	member, err := env.db.GetMemberByUserAndOrg(t.Context(), user.UID, env.org.UID)
	require.NoError(t, err)
	require.NoError(t, env.db.DeleteOrganizationMember(t.Context(), member.UID))
}

func targetTo(targetType models.EscalationTargetType, uid string) *models.EscalationPolicyTarget {
	return models.NewEscalationPolicyTarget("", targetType, &uid, 0)
}

// skippedBySource maps each skipped audit row's source to its reason.
func skippedBySource(t *testing.T, e *escEnv) map[string]string {
	t.Helper()

	out := map[string]string{}

	for _, row := range e.rows(t) {
		if row.Status == models.IncidentNotificationStatusSkipped {
			require.NotNil(t, row.SkipReason)
			require.NotContains(t, out, row.Source, "one row per target")
			out[row.Source] = *row.SkipReason
		}
	}

	return out
}

// eventPayloads returns the payloads of the incident's events of one type,
// and the payloads of all of them as one JSON text to search names in.
func eventPayloads(t *testing.T, e *escEnv, eventType models.EventType) ([]models.JSONMap, string) {
	t.Helper()

	events, err := e.db.ListEvents(t.Context(), &models.ListEventsFilter{
		OrganizationUID: e.org.UID, IncidentUID: &e.incident.UID,
	})
	require.NoError(t, err)

	var payloads []models.JSONMap

	all := make([]models.JSONMap, 0, len(events))

	for _, event := range events {
		all = append(all, event.Payload)

		if event.EventType == eventType {
			payloads = append(payloads, event.Payload)
		}
	}

	raw, err := json.Marshal(all)
	require.NoError(t, err)

	return payloads, string(raw)
}

func notificationJobs(t *testing.T, e *escEnv) int {
	t.Helper()

	jobs, err := e.jobs.ListJobs(t.Context(), e.org.UID,
		jobsvc.ListJobsOptions{Type: string(jobdef.JobTypeNotification)})
	require.NoError(t, err)

	return len(jobs)
}

// foreignTargets is a user, a schedule with somebody on call, and a channel,
// all of another organization.
type foreignTargets struct {
	user     *models.User
	schedule *models.OnCallSchedule
	channel  *models.Integration
}

func seedForeignTargets(t *testing.T, e *escEnv) *foreignTargets {
	t.Helper()

	ctx := t.Context()
	other := models.NewOrganization("other-org", "Other Org")
	require.NoError(t, e.db.CreateOrganization(ctx, other))

	user := models.NewUser("stranger@other.test")
	user.Name = "Foreign Stranger"
	require.NoError(t, e.db.CreateUser(ctx, user))
	joinOrg(t, e.db, other.UID, user, models.MemberRoleAdmin)

	schedule := seedSchedule(t, e.db, other.UID, "Foreign Rota")
	registerOnCall(t, schedule.UID, user)

	channel := models.NewIntegration(other.UID, models.ConnectionTypeWebhook, "Foreign Hook")
	channel.Enabled = true
	require.NoError(t, e.db.CreateChannel(ctx, channel))

	return &foreignTargets{user: user, schedule: schedule, channel: channel}
}

// A policy stored before the API checked its targets has no effect outside
// its organization, and still pages the valid targets of the same step.
func TestEscalationStep_SkipsTargetsOfAnotherOrganization(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEscEnv(t)
	foreign := seedForeignTargets(t, e)
	ana := e.user(t, "ana@acme.com")

	e.runStep(t,
		targetTo(models.EscalationTargetUser, foreign.user.UID),
		targetTo(models.EscalationTargetSchedule, foreign.schedule.UID),
		targetTo(models.EscalationTargetConnection, foreign.channel.UID),
		userTargetOf(ana),
	)

	r.Equal(1, e.sender.calls(), "only the member is emailed (the fallback: they have no route)")
	r.Equal([]string{"ana@acme.com"}, e.sender.msgs[0].Recipients.To)
	r.Zero(notificationJobs(t, e), "no job that could only fail is queued for the channel")

	r.Equal(map[string]string{
		models.IncidentNotificationSourceEscalationUser:       skipReasonTargetNotInOrg,
		models.IncidentNotificationSourceEscalationSchedule:   skipReasonTargetNotInOrg,
		models.IncidentNotificationSourceEscalationConnection: skipReasonTargetNotInOrg,
	}, skippedBySource(t, e))

	escalated, all := eventPayloads(t, e, models.EventTypeIncidentEscalated)
	r.Len(escalated, 1)
	r.EqualValues(3, escalated[0]["skipped"])

	targets, ok := escalated[0]["targets"].([]any)
	r.True(ok)
	r.Len(targets, 1)

	failed, _ := eventPayloads(t, e, models.EventTypeIncidentEscalationFailed)
	r.Len(failed, 3)

	r.NotContains(all, "Foreign")
	r.NotContains(all, foreign.user.UID)
	r.NotContains(all, foreign.schedule.UID)
	r.NotContains(all, foreign.channel.UID)
}

// Positive control: the organization's own schedule and channel are paged, and
// the event names them and the person on call.
func TestEscalationStep_PagesOwnScheduleAndChannel(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEscEnv(t)

	ana := e.user(t, "ana@acme.com")
	schedule := seedSchedule(t, e.db, e.org.UID, "Own Rota")
	registerOnCall(t, schedule.UID, ana)

	channel := models.NewIntegration(e.org.UID, models.ConnectionTypeWebhook, "Own Hook")
	channel.Enabled = true
	r.NoError(e.db.CreateChannel(t.Context(), channel))

	e.runStep(t,
		targetTo(models.EscalationTargetSchedule, schedule.UID),
		targetTo(models.EscalationTargetConnection, channel.UID),
	)

	r.Equal(1, e.sender.calls())
	r.Equal(1, notificationJobs(t, e))
	r.Empty(skippedBySource(t, e))

	escalated, all := eventPayloads(t, e, models.EventTypeIncidentEscalated)
	r.Len(escalated, 1)
	r.Contains(all, "Own Rota")
	r.Contains(all, "Own Hook")
	r.Contains(all, ana.UID, "the person on call")
}

// A target valid when the policy was saved stops being paged when its member
// leaves, named directly or through a schedule of the organization.
func TestEscalationStep_SkipsMemberWhoLeft(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEscEnv(t)

	gone := models.NewUser("gone@acme.com")
	gone.Name = "Gone Member"
	r.NoError(e.db.CreateUser(t.Context(), gone))
	joinOrg(t, e.db, e.org.UID, gone, models.MemberRoleUser)

	schedule := seedSchedule(t, e.db, e.org.UID, "Own Rota")
	registerOnCall(t, schedule.UID, gone)

	targets := func() []*models.EscalationPolicyTarget {
		return []*models.EscalationPolicyTarget{
			userTargetOf(gone), targetTo(models.EscalationTargetSchedule, schedule.UID),
		}
	}

	e.runStep(t, targets()...)
	r.Equal(2, e.sender.calls(), "positive control: a member is paged by both")

	leaveOrg(t, e.phoneTestEnv, gone)
	e.runStep(t, targets()...)

	r.Equal(2, e.sender.calls(), "nothing more is sent")
	r.Equal(map[string]string{
		models.IncidentNotificationSourceEscalationUser:     skipReasonTargetNotInOrg,
		models.IncidentNotificationSourceEscalationSchedule: skipReasonOnCallUserNotInOrg,
	}, skippedBySource(t, e))

	escalated, _ := eventPayloads(t, e, models.EventTypeIncidentEscalated)
	r.Len(escalated, 2)

	named := 0

	for _, payload := range escalated {
		if targets, ok := payload["targets"].([]any); ok {
			named += len(targets)
		}
	}

	r.Equal(2, named, "only the first run lists targets")

	// The rota can hand over between the check and the page: paging checks again.
	r.Zero(newRun().pageSchedule(t.Context(), e.jctx, slog.Default(), e.incident, &schedule.UID, nil))
	r.Equal(2, e.sender.calls())
}

// A service account stored as a target is no one to page either.
func TestEscalationStep_SkipsServiceAccount(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEscEnv(t)

	integration := models.NewIntegration(e.org.UID, models.ConnectionTypeA2A, "Triage bot")
	r.NoError(e.db.CreateChannel(t.Context(), integration))

	agent := models.NewUser("agent-x@agents.solidping.invalid")
	agent.AgentIntegrationUID = &integration.UID
	r.NoError(e.db.CreateUser(t.Context(), agent))
	joinOrg(t, e.db, e.org.UID, agent, models.MemberRoleViewer)

	e.runStep(t, userTargetOf(agent))

	r.Zero(e.sender.calls())
	r.Equal(map[string]string{
		models.IncidentNotificationSourceEscalationUser: skipReasonTargetServiceAcct,
	}, skippedBySource(t, e))
}

// A lookup that fails says so, instead of calling a valid target a stranger,
// and does not cost the other targets their page.
func TestEscalationStep_TargetLookupFailure(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEscEnv(t)
	ana := e.user(t, "ana@acme.com")

	channel := models.NewIntegration(e.org.UID, models.ConnectionTypeWebhook, "Own Hook")
	channel.Enabled = true
	r.NoError(e.db.CreateChannel(t.Context(), channel))

	schedule := seedSchedule(t, e.db, e.org.UID, "Own Rota")
	registerOnCall(t, schedule.UID, ana)

	fault := failQueries(e.db.DB(), `FROM "organization_members"`)
	e.runStep(t,
		userTargetOf(ana),
		targetTo(models.EscalationTargetSchedule, schedule.UID),
		targetTo(models.EscalationTargetConnection, channel.UID),
	)
	fault.requireFired(t)

	r.Zero(e.sender.calls())
	r.Equal(1, notificationJobs(t, e), "the channel is still paged")
	r.Equal(map[string]string{
		models.IncidentNotificationSourceEscalationUser:     skipReasonTargetLookupFailed,
		models.IncidentNotificationSourceEscalationSchedule: "schedule_resolve_failed",
	}, skippedBySource(t, e))
}

// A job queued for a channel of another organization before the step checked
// its targets cannot deliver: the incident is read in the channel's organization.
func TestNotificationJob_ForeignChannelNeverDelivers(t *testing.T) {
	t.Parallel()

	e := newEscEnv(t)
	foreign := seedForeignTargets(t, e)

	run := &NotificationJobRun{config: NotificationJobConfig{
		ConnectionUID: foreign.channel.UID, IncidentUID: e.incident.UID,
		EventType: string(models.EventTypeIncidentEscalated),
	}}
	require.ErrorIs(t, run.Run(t.Context(), e.jctx), ErrIncidentNotFound)
}

// A channel message names the people the step pages, so never a stranger.
func TestResolveOnCallMentions_IgnoresOtherOrganizations(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	r := require.New(t)
	fx := newMentionFixture(ctx, t, "mentions-foreign", true)

	other := models.NewOrganization("other-org", "Other Org")
	r.NoError(fx.dbSvc.CreateOrganization(ctx, other))

	stranger := models.NewUser("stranger@other.test")
	stranger.Name = "Foreign Stranger"
	r.NoError(fx.dbSvc.CreateUser(ctx, stranger))
	joinOrg(t, fx.dbSvc, other.UID, stranger, models.MemberRoleUser)

	foreignRota := seedSchedule(t, fx.dbSvc, other.UID, "Foreign Rota")
	registerOnCall(t, foreignRota.UID, stranger)

	// Its own schedule, with somebody who is not a member on call.
	ownRota := seedSchedule(t, fx.dbSvc, fx.org.UID, "Own Rota")
	registerOnCall(t, ownRota.UID, stranger)

	ana := fx.addUser(ctx, t, "ana@acme.test", "Ana")

	fx.attachPolicy(ctx, t, []*models.EscalationPolicyTarget{
		userTarget(stranger.UID, 0),
		targetTo(models.EscalationTargetSchedule, foreignRota.UID),
		targetTo(models.EscalationTargetSchedule, ownRota.UID),
		userTarget(ana.UID, 3),
	})

	mentions := ResolveOnCallMentions(ctx, fx.jctx, slog.Default(), fx.conn, fx.check, "incident.created", "")
	r.Len(mentions, 1)
	r.Equal("Ana", mentions[0].DisplayName)
}
