package installauth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
)

func setup(t *testing.T) (context.Context, *sqlite.Service, *models.Organization) {
	t.Helper()

	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	require.NoError(t, err)
	require.NoError(t, dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	org := models.NewOrganization("acme", "Acme")
	require.NoError(t, dbSvc.CreateOrganization(ctx, org))

	return ctx, dbSvc, org
}

func TestAuthorizeRoles(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		role       models.MemberRole // "" for a user outside the org
		superAdmin bool
		allowed    bool
		admin      bool
	}{
		{name: "owner", role: models.MemberRoleOwner, allowed: true, admin: true},
		{name: "admin", role: models.MemberRoleAdmin, allowed: true, admin: true},
		{name: "user", role: models.MemberRoleUser, allowed: true},
		{name: "viewer", role: models.MemberRoleViewer},
		{name: "not a member"},
		{name: "super admin", superAdmin: true, allowed: true, admin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx, dbSvc, org := setup(t)

			user := models.NewUser("someone@acme.test")
			user.SuperAdmin = tc.superAdmin
			r.NoError(dbSvc.CreateUser(ctx, user))

			if tc.role != "" {
				r.NoError(dbSvc.CreateOrganizationMember(ctx, models.NewOrganizationMember(org.UID, user.UID, tc.role)))
			}

			installer, err := AuthorizeBySlug(ctx, dbSvc, org.Slug, user.UID)
			if !tc.allowed {
				r.ErrorIs(err, ErrNotAuthorized)

				return
			}

			r.NoError(err)
			r.Equal(org.UID, installer.Org.UID)
			r.Equal(user.UID, installer.User.UID)
			r.Equal(tc.admin, installer.Admin)

			if tc.admin {
				r.NoError(installer.CheckTarget())
			} else {
				r.ErrorIs(installer.CheckTarget(), ErrAdminRequired)
				r.ErrorIs(installer.CheckTarget(), ErrNotAuthorized)
			}
		})
	}
}

func TestAuthorizeUnknown(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, dbSvc, org := setup(t)

	_, err := Authorize(ctx, dbSvc, "no-such-org", "no-such-user")
	r.ErrorIs(err, ErrNotAuthorized)

	_, err = AuthorizeBySlug(ctx, dbSvc, "no-such-org", "no-such-user")
	r.ErrorIs(err, ErrNotAuthorized)

	_, err = Authorize(ctx, dbSvc, org.UID, "no-such-user")
	r.ErrorIs(err, ErrNotAuthorized)

	_, err = Authorize(ctx, dbSvc, org.UID, "")
	r.ErrorIs(err, ErrNotAuthorized)

	admin, err := IsAdmin(ctx, dbSvc, org.UID, "no-such-user")
	r.NoError(err)
	r.False(admin)

	// A store that is down is not a refusal.
	r.NoError(dbSvc.Close())

	_, err = Authorize(ctx, dbSvc, org.UID, "no-such-user")
	r.Error(err)
	r.NotErrorIs(err, ErrNotAuthorized)

	_, err = IsAdmin(ctx, dbSvc, org.UID, "no-such-user")
	r.Error(err)
}

func TestRecordMove(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, dbSvc, org := setup(t)

	user := models.NewUser("admin@acme.test")
	r.NoError(dbSvc.CreateUser(ctx, user))

	conn := models.NewIntegration(org.UID, models.ConnectionTypeSlack, "Acme")
	r.NoError(dbSvc.CreateChannel(ctx, conn))

	moves := func() []*models.Event {
		events, err := dbSvc.ListEvents(ctx, &models.ListEventsFilter{
			OrganizationUID: org.UID,
			EventTypes:      []models.EventType{models.EventTypeIntegrationUpdated},
		})
		r.NoError(err)

		return events
	}

	RecordMove(ctx, dbSvc, conn, user.UID, "team_id", "", "T-NEW")
	RecordMove(ctx, dbSvc, conn, user.UID, "team_id", "T-NEW", "T-NEW")
	r.Empty(moves(), "a first connection and a token refresh are not moves")

	RecordMove(ctx, dbSvc, conn, user.UID, "team_id", "T-OLD", "T-NEW")

	events := moves()
	r.Len(events, 1)
	r.Equal(map[string]any{"team_id": map[string]any{"from": "T-OLD", "to": "T-NEW"}}, events[0].Payload["changes"])
	r.Equal(user.UID, *events[0].ActorUID)
}
