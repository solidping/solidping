package escalationpolicies_test

// Integration tests for the escalation-policy service against an in-memory
// sqlite backend, focused on uid addressing for GET/PATCH/DELETE.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/escalationpolicies"
)

func newPolicyTestService(t *testing.T) (*escalationpolicies.Service, *models.Organization) {
	t.Helper()

	dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	require.NoError(t, err)

	t.Cleanup(func() { _ = dbSvc.Close() })

	require.NoError(t, dbSvc.Initialize(t.Context()))

	org := models.NewOrganization("test", "")
	require.NoError(t, dbSvc.CreateOrganization(t.Context(), org))

	return escalationpolicies.NewService(dbSvc), org
}

func createTestPolicy(
	t *testing.T, svc *escalationpolicies.Service, orgUID, name string,
) *models.EscalationPolicy {
	t.Helper()

	policy, err := svc.CreatePolicy(t.Context(), &escalationpolicies.CreatePolicyInput{
		OrganizationUID: orgUID,
		Name:            name,
		Steps: []escalationpolicies.StepInput{
			{
				DelaySeconds: 0,
				Targets: []escalationpolicies.TargetInput{
					{Type: models.EscalationTargetAllAdmins},
				},
			},
		},
	})
	require.NoError(t, err)

	return policy
}

func TestServiceGetPolicy(t *testing.T) {
	t.Parallel()

	svc, org := newPolicyTestService(t)
	policy := createTestPolicy(t, svc, org.UID, "oncall")

	t.Run("by uid", func(t *testing.T) {
		t.Parallel()

		detail, err := svc.GetPolicy(t.Context(), org.UID, policy.UID)
		require.NoError(t, err)
		require.Equal(t, policy.UID, detail.Policy.UID)
		require.Len(t, detail.Steps, 1)
	})

	t.Run("slug-shaped identifier returns not found", func(t *testing.T) {
		t.Parallel()

		_, err := svc.GetPolicy(t.Context(), org.UID, "oncall")
		require.ErrorIs(t, err, escalationpolicies.ErrPolicyNotFound)
	})

	t.Run("unknown uid returns not found", func(t *testing.T) {
		t.Parallel()

		_, err := svc.GetPolicy(t.Context(), org.UID, "00000000-0000-0000-0000-000000000000")
		require.ErrorIs(t, err, escalationpolicies.ErrPolicyNotFound)
	})
}

func TestServiceUpdatePolicy(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, org := newPolicyTestService(t)
	policy := createTestPolicy(t, svc, org.UID, "oncall")

	newName := "On-Call Policy"

	// Update addressed by UID.
	detail, err := svc.UpdatePolicy(t.Context(), org.UID, policy.UID, &escalationpolicies.UpdatePolicyInput{
		Name: &newName,
	})
	r.NoError(err)
	r.Equal("On-Call Policy", detail.Policy.Name)

	// A slug-shaped identifier no longer resolves → not found.
	_, err = svc.UpdatePolicy(t.Context(), org.UID, "oncall", &escalationpolicies.UpdatePolicyInput{
		Name: &newName,
	})
	r.ErrorIs(err, escalationpolicies.ErrPolicyNotFound)
}

func TestServiceDeletePolicy(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, org := newPolicyTestService(t)

	// Delete by UID.
	p1 := createTestPolicy(t, svc, org.UID, "byuid")
	r.NoError(svc.DeletePolicy(t.Context(), org.UID, p1.UID))
	_, err := svc.GetPolicy(t.Context(), org.UID, p1.UID)
	r.ErrorIs(err, escalationpolicies.ErrPolicyNotFound)

	// A slug-shaped identifier no longer resolves → not found.
	r.ErrorIs(svc.DeletePolicy(t.Context(), org.UID, "ghost"), escalationpolicies.ErrPolicyNotFound)
}

// TestServiceDeletePolicyInUseThroughAncestorGroup covers nested check groups
// (spec 2026-12-08-02): a policy set on a grandparent group is in use while a
// check two levels below it has an open incident.
func TestServiceDeletePolicyInUseThroughAncestorGroup(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	t.Cleanup(func() { _ = dbSvc.Close() })
	r.NoError(dbSvc.Initialize(ctx))

	org := models.NewOrganization("nested", "")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	svc := escalationpolicies.NewService(dbSvc)
	inUse := createTestPolicy(t, svc, org.UID, "root-policy")
	unused := createTestPolicy(t, svc, org.UID, "unused-policy")

	root := models.NewCheckGroup(org.UID, "root", "root")
	root.EscalationPolicyUID = &inUse.UID
	r.NoError(dbSvc.CreateCheckGroup(ctx, root))
	child := models.NewCheckGroup(org.UID, "child", "child")
	child.ParentUID = &root.UID
	r.NoError(dbSvc.CreateCheckGroup(ctx, child))
	leaf := models.NewCheckGroup(org.UID, "leaf", "leaf")
	leaf.ParentUID = &child.UID
	r.NoError(dbSvc.CreateCheckGroup(ctx, leaf))

	check := models.NewCheck(org.UID, "leaf-check", "http")
	check.CheckGroupUID = &leaf.UID
	r.NoError(dbSvc.CreateCheck(ctx, check))
	r.NoError(dbSvc.CreateIncident(ctx, models.NewIncident(org.UID, check.UID, time.Now(), "down")))

	r.ErrorIs(svc.DeletePolicy(ctx, org.UID, inUse.UID), escalationpolicies.ErrPolicyInUse)
	// Positive control: a policy nothing in the chain names deletes fine.
	r.NoError(svc.DeletePolicy(ctx, org.UID, unused.UID))
}

// TestServiceCreatePolicyRejectsAgent: the user of an AI agent (spec
// 2026-12-11-12) is never an escalation target, on create as on update.
func TestServiceCreatePolicyRejectsAgent(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	r.NoError(err)
	t.Cleanup(func() { _ = dbSvc.Close() })
	r.NoError(dbSvc.Initialize(t.Context()))

	org := models.NewOrganization("test", "")
	r.NoError(dbSvc.CreateOrganization(t.Context(), org))

	svc := escalationpolicies.NewService(dbSvc)

	integration := models.NewIntegration(org.UID, models.ConnectionTypeA2A, "Triage bot")
	r.NoError(dbSvc.CreateChannel(t.Context(), integration))

	agent := models.NewUser("agent-x@agents.solidping.invalid")
	agent.AgentIntegrationUID = &integration.UID
	r.NoError(dbSvc.CreateUser(t.Context(), agent))
	r.NoError(dbSvc.CreateOrganizationMember(t.Context(),
		models.NewOrganizationMember(org.UID, agent.UID, models.MemberRoleViewer)))

	person := models.NewUser("person@acme.test")
	r.NoError(dbSvc.CreateUser(t.Context(), person))
	r.NoError(dbSvc.CreateOrganizationMember(t.Context(),
		models.NewOrganizationMember(org.UID, person.UID, models.MemberRoleUser)))

	steps := func(userUID string) []escalationpolicies.StepInput {
		return []escalationpolicies.StepInput{{
			Targets: []escalationpolicies.TargetInput{
				{Type: models.EscalationTargetAllAdmins},
				{Type: models.EscalationTargetUser, UID: userUID},
			},
		}}
	}

	_, err = svc.CreatePolicy(t.Context(), &escalationpolicies.CreatePolicyInput{
		OrganizationUID: org.UID, Name: "agent", Steps: steps(agent.UID),
	})
	r.ErrorIs(err, escalationpolicies.ErrTargetIsServiceAccount)

	policy, err := svc.CreatePolicy(t.Context(), &escalationpolicies.CreatePolicyInput{
		OrganizationUID: org.UID, Name: "person", Steps: steps(person.UID),
	})
	r.NoError(err, "positive control: a person is accepted")

	agentSteps := steps(agent.UID)
	_, err = svc.UpdatePolicy(t.Context(), org.UID, policy.UID,
		&escalationpolicies.UpdatePolicyInput{Steps: &agentSteps})
	r.ErrorIs(err, escalationpolicies.ErrTargetIsServiceAccount)
}

// orgTargets is one target of each type that names something, all of one
// organization.
type orgTargets struct {
	user     *models.User
	schedule *models.OnCallSchedule
	channel  *models.Integration
}

func seedOrgTargets(t *testing.T, dbSvc db.Service, orgUID string) *orgTargets {
	t.Helper()

	ctx := t.Context()

	user := models.NewUser("user-" + orgUID + "@acme.test")
	require.NoError(t, dbSvc.CreateUser(ctx, user))
	require.NoError(t, dbSvc.CreateOrganizationMember(ctx,
		models.NewOrganizationMember(orgUID, user.UID, models.MemberRoleUser)))

	schedule := models.NewOnCallSchedule(orgUID, "rota", "UTC", models.RotationTypeDaily)
	require.NoError(t, dbSvc.CreateOnCallSchedule(ctx, schedule))

	channel := models.NewIntegration(orgUID, models.ConnectionTypeWebhook, "hook")
	require.NoError(t, dbSvc.CreateChannel(ctx, channel))

	return &orgTargets{user: user, schedule: schedule, channel: channel}
}

// TestServiceRejectsTargetsOutsideOrganization: a target of another
// organization and one that does not exist get the same answer, on create as on
// update, so it never says that a UID exists somewhere else.
func TestServiceRejectsTargetsOutsideOrganization(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org := newAuditTestService(t)

	other := models.NewOrganization("other", "Other")
	r.NoError(dbSvc.CreateOrganization(t.Context(), other))

	own := seedOrgTargets(t, dbSvc, org.UID)
	foreign := seedOrgTargets(t, dbSvc, other.UID)

	// The refused target is the second one of the second step.
	steps := func(target escalationpolicies.TargetInput) []escalationpolicies.StepInput {
		return []escalationpolicies.StepInput{
			{Targets: []escalationpolicies.TargetInput{
				{Type: models.EscalationTargetUser, UID: own.user.UID},
				{Type: models.EscalationTargetSchedule, UID: own.schedule.UID},
				{Type: models.EscalationTargetConnection, UID: own.channel.UID},
			}},
			{Targets: []escalationpolicies.TargetInput{{Type: models.EscalationTargetAllAdmins}, target}},
		}
	}

	policy, err := svc.CreatePolicy(t.Context(), &escalationpolicies.CreatePolicyInput{
		OrganizationUID: org.UID, Name: "own",
		Steps: steps(escalationpolicies.TargetInput{Type: models.EscalationTargetUser, UID: own.user.UID}),
	})
	r.NoError(err, "positive control: the organization's own targets are accepted")

	tests := []struct {
		name   string
		target escalationpolicies.TargetInput
	}{
		{"foreign user", escalationpolicies.TargetInput{Type: models.EscalationTargetUser, UID: foreign.user.UID}},
		{"foreign schedule", escalationpolicies.TargetInput{
			Type: models.EscalationTargetSchedule, UID: foreign.schedule.UID,
		}},
		{"foreign channel", escalationpolicies.TargetInput{
			Type: models.EscalationTargetConnection, UID: foreign.channel.UID,
		}},
		{"unknown user", escalationpolicies.TargetInput{Type: models.EscalationTargetUser, UID: uuid.NewString()}},
		{"unknown schedule", escalationpolicies.TargetInput{
			Type: models.EscalationTargetSchedule, UID: uuid.NewString(),
		}},
		{"unknown channel", escalationpolicies.TargetInput{
			Type: models.EscalationTargetConnection, UID: uuid.NewString(),
		}},
	}

	const want = "step 2, target 2: target not found in this organization"

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			bad := steps(tt.target)

			_, err := svc.CreatePolicy(t.Context(), &escalationpolicies.CreatePolicyInput{
				OrganizationUID: org.UID, Name: tt.name, Steps: bad,
			})
			r.ErrorIs(err, escalationpolicies.ErrTargetNotInOrg)
			r.EqualError(err, want)

			_, err = svc.UpdatePolicy(t.Context(), org.UID, policy.UID,
				&escalationpolicies.UpdatePolicyInput{Steps: &bad})
			r.ErrorIs(err, escalationpolicies.ErrTargetNotInOrg)
			r.EqualError(err, want)

			detail, err := svc.GetPolicy(t.Context(), org.UID, policy.UID)
			r.NoError(err)
			r.Len(detail.Steps, 2, "the refused update changed nothing")
			r.Equal(own.user.UID, *detail.Steps[1].Targets[1].TargetUID)
		})
	}
}

// TestServiceUpdateKeepsStaleTargets: a member leaving does not lock the rest
// of the policy, but steps sent again must be valid.
func TestServiceUpdateKeepsStaleTargets(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	svc, dbSvc, org := newAuditTestService(t)
	ctx := t.Context()

	own := seedOrgTargets(t, dbSvc, org.UID)
	steps := []escalationpolicies.StepInput{{
		Targets: []escalationpolicies.TargetInput{{Type: models.EscalationTargetUser, UID: own.user.UID}},
	}}

	policy, err := svc.CreatePolicy(ctx, &escalationpolicies.CreatePolicyInput{
		OrganizationUID: org.UID, Name: "primary", Steps: steps,
	})
	r.NoError(err)

	member, err := dbSvc.GetMemberByUserAndOrg(ctx, own.user.UID, org.UID)
	r.NoError(err)
	r.NoError(dbSvc.DeleteOrganizationMember(ctx, member.UID))

	name := "renamed"
	detail, err := svc.UpdatePolicy(ctx, org.UID, policy.UID, &escalationpolicies.UpdatePolicyInput{Name: &name})
	r.NoError(err)
	r.Equal(name, detail.Policy.Name)
	r.Len(detail.Steps[0].Targets, 1, "the stale target is kept")

	_, err = svc.UpdatePolicy(ctx, org.UID, policy.UID, &escalationpolicies.UpdatePolicyInput{Steps: &steps})
	r.ErrorIs(err, escalationpolicies.ErrTargetNotInOrg)
}
