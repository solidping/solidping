package slack

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

const (
	oldTeamID   = "T-OLD"
	oldBotToken = "xoxb-old"
	newBotToken = "xoxb-bot" // granted by the fake OAuth exchange
)

// seedConnectedSlack creates a Slack integration connected to teamID, with the
// settings an operator chose since.
func seedConnectedSlack(
	ctx context.Context, t *testing.T, svc *Service, orgUID, teamID string,
) *models.Integration {
	t.Helper()

	conn := slackConnectionFixtureWithToken(orgUID, teamID, oldBotToken, time.Now())
	conn.Name = "On-call alerts"
	conn.Settings["channel_id"] = "C-ALERTS"
	conn.Settings["mention_on_call"] = true
	conn.Settings["installed_by_user_id"] = "U-first"
	require.NoError(t, svc.db.CreateChannel(ctx, conn))

	return conn
}

// setRole changes the role of an existing member.
func setRole(ctx context.Context, t *testing.T, svc *Service, orgUID, userUID string, role models.MemberRole) {
	t.Helper()

	member, err := svc.db.GetMemberByUserAndOrg(ctx, userUID, orgUID)
	require.NoError(t, err)
	require.NoError(t, svc.db.UpdateOrganizationMember(ctx, member.UID, models.OrganizationMemberUpdate{Role: &role}))
}

// workspaceMoves lists the integration.updated events of an org.
func workspaceMoves(ctx context.Context, t *testing.T, svc *Service, orgUID string) []*models.Event {
	t.Helper()

	events, err := svc.db.ListEvents(ctx, &models.ListEventsFilter{
		OrganizationUID: orgUID,
		EventTypes:      []models.EventType{models.EventTypeIntegrationUpdated},
	})
	require.NoError(t, err)

	return events
}

// TestReinstallRefusedAfterDemotion: an admin starts an install over an existing
// integration, is demoted, then completes it. Nothing may change.
func TestReinstallRefusedAfterDemotion(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc := setupInstallService(t, memberTeamID, nil)
	org, member := seedMemberOrg(ctx, t, svc)
	conn := seedConnectedSlack(ctx, t, svc, org.UID, oldTeamID)

	authorizeURL, binding, err := svc.BuildOrgInstallURL(ctx, org.UID, org.Slug, conn.UID, member.UID)
	r.NoError(err)

	setRole(ctx, t, svc, org.UID, member.UID, models.MemberRoleUser)

	rec := driveMemberCallback(ctx, t, svc, authorizeURL, binding)
	r.Equal(http.StatusFound, rec.Code)
	r.Equal(installErrorPage+"?reason=install_not_authorized", rec.Header().Get("Location"))

	after, err := svc.db.GetChannel(ctx, conn.UID)
	r.NoError(err)
	r.Equal(oldTeamID, after.Settings[settingsKeyTeamID])
	r.Equal(oldBotToken, mustBotToken(ctx, t, svc, after))
	r.Empty(workspaceMoves(ctx, t, svc, org.UID))
}

// TestAdminReinstall is the positive control: an admin reconnects an integration
// to the same workspace, or moves it to another one, which is audited.
func TestAdminReinstall(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		from  string
		moved bool
	}{
		{name: "same workspace", from: memberTeamID},
		{name: "another workspace", from: oldTeamID, moved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx, svc := setupInstallService(t, memberTeamID, nil)
			org, admin := seedMemberOrgWithEmail(ctx, t, svc, models.MemberRoleAdmin, "admin@acme.test", false)
			conn := seedConnectedSlack(ctx, t, svc, org.UID, tc.from)

			authorizeURL, binding, err := svc.BuildOrgInstallURL(ctx, org.UID, org.Slug, conn.UID, admin.UID)
			r.NoError(err)

			rec := driveMemberCallback(ctx, t, svc, authorizeURL, binding)
			r.Contains(rec.Header().Get("Location"), "/integrations/"+conn.UID)

			after, err := svc.db.GetChannel(ctx, conn.UID)
			r.NoError(err)
			r.Equal(memberTeamID, after.Settings[settingsKeyTeamID])
			r.Equal(newBotToken, mustBotToken(ctx, t, svc, after))

			events := workspaceMoves(ctx, t, svc, org.UID)
			if !tc.moved {
				r.Empty(events)

				return
			}

			r.Len(events, 1)
			r.Equal(map[string]any{
				settingsKeyTeamID: map[string]any{"from": oldTeamID, "to": memberTeamID},
			}, events[0].Payload["changes"])
			r.Equal(admin.UID, *events[0].ActorUID)
		})
	}
}

// TestUserInstallOnlyRefreshesToken: without a target, a `user` whose workspace
// the org already has refreshes its token and nothing else.
func TestUserInstallOnlyRefreshesToken(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc := setupInstallService(t, memberTeamID, nil)
	org, member := seedMemberOrgWithEmail(ctx, t, svc, models.MemberRoleUser, "user@acme.test", false)
	conn := seedConnectedSlack(ctx, t, svc, org.UID, memberTeamID)

	rec := runMemberCallback(ctx, t, svc, org, member)
	r.Contains(rec.Header().Get("Location"), "/integrations/"+conn.UID)

	assertOnlyTokenRefreshed(ctx, t, svc, conn)
}

// TestPublicInstallOnlyRefreshesToken is the same rule for a Marketplace
// install completed by someone who is not an admin of the org.
func TestPublicInstallOnlyRefreshesToken(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc := setupInstallService(t, memberTeamID, nil)
	org, _ := seedMemberOrg(ctx, t, svc)
	r.NoError(svc.db.CreateOrganizationProvider(ctx,
		models.NewOrganizationProvider(org.UID, models.ProviderTypeSlack, memberTeamID)))
	conn := seedConnectedSlack(ctx, t, svc, org.UID, memberTeamID)

	r.Equal(org.Slug, runInstallCallback(ctx, t, svc).OrgSlug)

	assertOnlyTokenRefreshed(ctx, t, svc, conn)
}

func assertOnlyTokenRefreshed(ctx context.Context, t *testing.T, svc *Service, before *models.Integration) {
	t.Helper()

	r := require.New(t)

	after, err := svc.db.GetChannel(ctx, before.UID)
	r.NoError(err)
	r.Equal(newBotToken, mustBotToken(ctx, t, svc, after))
	r.Equal(before.Name, after.Name)
	r.Equal(models.JSONMap{
		settingsKeyTeamID:      memberTeamID,
		"channel_id":           "C-ALERTS",
		"mention_on_call":      true,
		"installed_by_user_id": "U-first",
		"bot_user_id":          "B1",
		"scopes":               []any{"chat:write"},
	}, after.Settings)
}

// TestReinstallNeedsKnownAdmin covers the states and targets the dashboard never
// produces: a target with no installing member, and one the org does not own.
func TestReinstallNeedsKnownAdmin(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc := setupInstallService(t, memberTeamID, nil)
	org, admin := seedMemberOrg(ctx, t, svc)
	conn := seedConnectedSlack(ctx, t, svc, org.UID, oldTeamID)

	_, _, err := svc.BuildOrgInstallURL(ctx, org.UID, org.Slug, conn.UID, "")
	r.ErrorIs(err, ErrInstallNotAuthorized)

	authorizeURL, err := svc.BuildInstallURL(ctx, "dashboard", conn.UID, org.Slug)
	r.NoError(err)

	_, err = svc.HandleOAuthCallback(ctx, "mock-code", extractStateParam(t, authorizeURL), "")
	r.ErrorIs(err, ErrInstallNotAuthorized)

	other := models.NewOrganization("acme-other", "Acme Other")
	r.NoError(svc.db.CreateOrganization(ctx, other))
	foreign := seedConnectedSlack(ctx, t, svc, other.UID, oldTeamID)

	authorizeURL, binding, err := svc.buildInstallURL(ctx, "dashboard", foreign.UID, org.Slug, admin.UID)
	r.NoError(err)

	_, err = svc.HandleOAuthCallback(ctx, "mock-code", extractStateParam(t, authorizeURL), binding)
	r.ErrorIs(err, ErrConnectionNotFound)

	for _, uid := range []string{conn.UID, foreign.UID} {
		after, getErr := svc.db.GetChannel(ctx, uid)
		r.NoError(getErr)
		r.Equal(oldTeamID, after.Settings[settingsKeyTeamID])
	}
}
