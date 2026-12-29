package discord

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

const oldGuildID = "G-OLD"

// seedConnectedDiscord creates a Discord integration installed in guildID ("" for
// the empty one the dashboard creates before the install).
func seedConnectedDiscord(
	ctx context.Context, t *testing.T, svc *Service, orgUID, guildID string,
) *models.Integration {
	t.Helper()

	conn := models.NewIntegration(orgUID, models.ConnectionTypeDiscord, "On-call alerts")
	conn.Settings = models.JSONMap{}

	if guildID != "" {
		conn.Settings["guild_id"] = guildID
		conn.Settings["channel_id"] = "C-ALERTS"
	}

	require.NoError(t, svc.db.CreateChannel(ctx, conn))

	return conn
}

func seedAcme(ctx context.Context, t *testing.T, svc *Service) *models.Organization {
	t.Helper()

	org := models.NewOrganization("acme", "Acme")
	require.NoError(t, svc.db.CreateOrganization(ctx, org))

	return org
}

// guildMoves lists the integration.updated events of an org.
func guildMoves(ctx context.Context, t *testing.T, svc *Service, orgUID string) []*models.Event {
	t.Helper()

	events, err := svc.db.ListEvents(ctx, &models.ListEventsFilter{
		OrganizationUID: orgUID,
		EventTypes:      []models.EventType{models.EventTypeIntegrationUpdated},
	})
	require.NoError(t, err)

	return events
}

// TestInstallURLOverExistingNeedsAdmin drives the endpoint: naming an existing
// integration takes an admin, connecting a new server does not.
func TestInstallURLOverExistingNeedsAdmin(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, _ := setupDiscordService(t)
	org := seedAcme(ctx, t, svc)
	conn := seedConnectedDiscord(ctx, t, svc, org.UID, oldGuildID)
	handler := NewHandler(svc, svc.cfg)

	post := func(user *models.User, body string) *httptest.ResponseRecorder {
		reqCtx := context.WithValue(ctx, base.ContextKeyOrganization, org)
		if user != nil {
			reqCtx = context.WithValue(reqCtx, base.ContextKeyUser, user)
		}

		rec := httptest.NewRecorder()
		r.NoError(handler.BuildInstallURLForOrg(rec, httptest.NewRequestWithContext(
			reqCtx, http.MethodPost, "/install-url", strings.NewReader(body))))

		return rec
	}

	user := seedMember(ctx, t, svc, org.UID, models.MemberRoleUser)
	admin := seedMember(ctx, t, svc, org.UID, models.MemberRoleAdmin)
	target := `{"channelUid":"` + conn.UID + `"}`

	refused := post(user, target)
	r.Equal(http.StatusForbidden, refused.Code)
	r.Empty(refused.Result().Cookies(), "no install is started")

	r.Equal(http.StatusOK, post(user, "").Code)
	r.Equal(http.StatusOK, post(admin, target).Code)
	r.Equal(http.StatusUnauthorized, post(nil, "").Code)
	r.Equal(http.StatusNotFound, post(admin, `{"channelUid":"no-such-integration"}`).Code)
}

// TestInstallRefusedAfterRoleLoss: the role is read again when Discord comes
// back. A refused install writes nothing: no guild, no mapping, no trace.
func TestInstallRefusedAfterRoleLoss(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		target   bool
		demoteTo models.MemberRole
	}{
		{name: "admin demoted to user, existing integration", target: true, demoteTo: models.MemberRoleUser},
		{name: "admin demoted to viewer, new integration", demoteTo: models.MemberRoleViewer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx, svc, fake := setupDiscordService(t)
			org := seedAcme(ctx, t, svc)
			conn := seedConnectedDiscord(ctx, t, svc, org.UID, oldGuildID)
			admin := seedMember(ctx, t, svc, org.UID, models.MemberRoleAdmin)

			target := ""
			if tc.target {
				target = conn.UID
			}

			authorizeURL, binding, err := svc.BuildOrgInstallURL(ctx, org.UID, org.Slug, target, admin.UID)
			r.NoError(err)

			member, err := svc.db.GetMemberByUserAndOrg(ctx, admin.UID, org.UID)
			r.NoError(err)
			r.NoError(svc.db.UpdateOrganizationMember(
				ctx, member.UID, models.OrganizationMemberUpdate{Role: &tc.demoteTo}))

			_, err = svc.HandleOAuthCallback(ctx, "fake-code", stateOf(t, authorizeURL), binding)
			r.ErrorIs(err, ErrInstallNotAuthorized)

			after, err := svc.db.GetChannel(ctx, conn.UID)
			r.NoError(err)
			r.Equal(conn.Settings, after.Settings)

			_, err = svc.db.GetChannelByPropertyForOrg(
				ctx, org.UID, string(models.ConnectionTypeDiscord), "guild_id", fake.guild.ID)
			r.ErrorIs(err, sql.ErrNoRows)

			_, err = svc.db.GetOrganizationProviderByProviderID(ctx, models.ProviderTypeDiscord, fake.guild.ID)
			r.ErrorIs(err, sql.ErrNoRows)

			traced, err := hasInstallTrace(ctx, svc.db, org.UID, fake.guild.ID)
			r.NoError(err)
			r.False(traced)
		})
	}
}

// TestAdminInstallOverExisting is the positive control: an admin fills the empty
// integration the dashboard created, reconnects one, or moves it, and only the
// move is audited.
func TestAdminInstallOverExisting(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		from  string
		moved bool
	}{
		{name: "empty integration"},
		{name: "same server", from: "G-ACME"},
		{name: "another server", from: oldGuildID, moved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx, svc, fake := setupDiscordService(t)
			org := seedAcme(ctx, t, svc)
			conn := seedConnectedDiscord(ctx, t, svc, org.UID, tc.from)
			admin := seedMember(ctx, t, svc, org.UID, models.MemberRoleAdmin)

			authorizeURL, binding, err := svc.BuildOrgInstallURL(ctx, org.UID, org.Slug, conn.UID, admin.UID)
			r.NoError(err)

			result, err := svc.HandleOAuthCallback(ctx, "fake-code", stateOf(t, authorizeURL), binding)
			r.NoError(err)
			r.Equal(conn.UID, result.ConnectionUID)

			after, err := svc.db.GetChannel(ctx, conn.UID)
			r.NoError(err)
			r.Equal(fake.guild.ID, after.Settings["guild_id"])

			events := guildMoves(ctx, t, svc, org.UID)
			if !tc.moved {
				r.Empty(events)

				return
			}

			r.Len(events, 1)
			r.Equal(map[string]any{
				"guild_id": map[string]any{"from": oldGuildID, "to": fake.guild.ID},
			}, events[0].Payload["changes"])
			r.Equal(admin.UID, *events[0].ActorUID)
		})
	}
}

// TestUserInstallLeavesExistingAlone: without a target, a `user` connects a new
// server, but changes nothing on the integration the org has for it.
func TestUserInstallLeavesExistingAlone(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, fake := setupDiscordService(t)
	org := seedAcme(ctx, t, svc)
	user := seedMember(ctx, t, svc, org.UID, models.MemberRoleUser)

	install := func() *models.Integration {
		authorizeURL, binding, err := svc.BuildOrgInstallURL(ctx, org.UID, org.Slug, "", user.UID)
		r.NoError(err)

		result, err := svc.HandleOAuthCallback(ctx, "fake-code", stateOf(t, authorizeURL), binding)
		r.NoError(err)

		conn, err := svc.db.GetChannel(ctx, result.ConnectionUID)
		r.NoError(err)

		return conn
	}

	created := install()
	r.Equal(fake.guild.ID, created.Settings["guild_id"])

	name := "Renamed by an admin"
	r.NoError(svc.db.UpdateChannel(ctx, created.UID, &models.IntegrationUpdate{Name: &name}))

	again := install()
	r.Equal(created.UID, again.UID)
	r.Equal(name, again.Name)
	r.Equal(created.Settings, again.Settings)
}

// TestInstallOverMissingIntegration: an integration deleted while the member was
// on Discord is not recreated, and the guild is not mapped to the org.
func TestInstallOverMissingIntegration(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, fake := setupDiscordService(t)
	org := seedAcme(ctx, t, svc)
	conn := seedConnectedDiscord(ctx, t, svc, org.UID, "")
	admin := seedMember(ctx, t, svc, org.UID, models.MemberRoleAdmin)

	authorizeURL, binding, err := svc.BuildOrgInstallURL(ctx, org.UID, org.Slug, conn.UID, admin.UID)
	r.NoError(err)
	r.NoError(svc.db.DeleteChannel(ctx, conn.UID))

	_, err = svc.HandleOAuthCallback(ctx, "fake-code", stateOf(t, authorizeURL), binding)
	r.ErrorIs(err, ErrConnectionNotFound)

	_, err = svc.db.GetOrganizationProviderByProviderID(ctx, models.ProviderTypeDiscord, fake.guild.ID)
	r.ErrorIs(err, sql.ErrNoRows)
}

// TestInstallOverExistingNeedsMember covers a state naming a target and nobody.
func TestInstallOverExistingNeedsMember(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, _ := setupDiscordService(t)
	org := seedAcme(ctx, t, svc)
	conn := seedConnectedDiscord(ctx, t, svc, org.UID, oldGuildID)

	_, _, err := svc.BuildOrgInstallURL(ctx, org.UID, org.Slug, conn.UID, "")
	r.ErrorIs(err, ErrInstallNotAuthorized)

	authorizeURL, binding, err := svc.BuildInstallURL(ctx, conn.UID, "", "")
	r.NoError(err)

	_, err = svc.HandleOAuthCallback(ctx, "fake-code", stateOf(t, authorizeURL), binding)
	r.ErrorIs(err, ErrInstallNotAuthorized)
}
