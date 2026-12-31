package escalationtarget_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/escalationtarget"
)

func TestCheck(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	r := require.New(t)

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	t.Cleanup(func() { _ = dbSvc.Close() })
	r.NoError(dbSvc.Initialize(ctx))

	org := models.NewOrganization("acme", "Acme")
	r.NoError(dbSvc.CreateOrganization(ctx, org))
	other := models.NewOrganization("other", "Other")
	r.NoError(dbSvc.CreateOrganization(ctx, other))

	bot := models.NewIntegration(org.UID, models.ConnectionTypeA2A, "bot")
	r.NoError(dbSvc.CreateChannel(ctx, bot))

	user := func(email string, orgUID string, agent bool) string {
		u := models.NewUser(email)
		if agent {
			u.AgentIntegrationUID = &bot.UID
		}

		r.NoError(dbSvc.CreateUser(ctx, u))
		r.NoError(dbSvc.CreateOrganizationMember(ctx, models.NewOrganizationMember(orgUID, u.UID, models.MemberRoleUser)))

		return u.UID
	}

	member := user("member@acme.test", org.UID, false)
	agent := user("agent@acme.test", org.UID, true)
	stranger := user("stranger@other.test", other.UID, false)

	deleted := user("deleted@acme.test", org.UID, false)
	r.NoError(dbSvc.DeleteUser(ctx, deleted))

	tests := []struct {
		name       string
		orgUID     string
		targetType models.EscalationTargetType
		uid        string
		want       error
	}{
		{"all admins", org.UID, models.EscalationTargetAllAdmins, "", nil},
		{"member", org.UID, models.EscalationTargetUser, member, nil},
		{"service account", org.UID, models.EscalationTargetUser, agent, escalationtarget.ErrServiceAccount},
		{
			"service account of another organization", other.UID, models.EscalationTargetUser, agent,
			escalationtarget.ErrNotInOrganization,
		},
		{"stranger", org.UID, models.EscalationTargetUser, stranger, escalationtarget.ErrNotInOrganization},
		{"deleted user", org.UID, models.EscalationTargetUser, deleted, escalationtarget.ErrNotInOrganization},
		{"unknown", org.UID, models.EscalationTargetSchedule, uuid.NewString(), escalationtarget.ErrNotInOrganization},
		{"not a uid", org.UID, models.EscalationTargetConnection, "nope", escalationtarget.ErrNotInOrganization},
		{"channel", org.UID, models.EscalationTargetConnection, bot.UID, nil},
		{"foreign channel", other.UID, models.EscalationTargetConnection, bot.UID, escalationtarget.ErrNotInOrganization},
	}

	for _, tt := range tests {
		r.ErrorIs(escalationtarget.Check(ctx, dbSvc, tt.orgUID, tt.targetType, tt.uid), tt.want, tt.name)
	}

	// A failed lookup is neither answer.
	r.NoError(dbSvc.Close())

	err = escalationtarget.Check(ctx, dbSvc, org.UID, models.EscalationTargetUser, member)
	r.ErrorContains(err, "check user target")
	r.NotErrorIs(err, escalationtarget.ErrNotInOrganization)
}
