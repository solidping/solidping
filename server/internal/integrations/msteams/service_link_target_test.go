package msteams

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/integrations/installauth"
)

const otherTenantID = "22222222-3333-4444-5555-666666666666"

// tenantOf returns the tenant a connection is linked to.
func tenantOf(ctx context.Context, t *testing.T, svc *Service, connUID string) string {
	t.Helper()

	conn, err := svc.db.GetChannel(ctx, connUID)
	require.NoError(t, err)

	tenantID, _ := conn.Settings["tenant_id"].(string)

	return tenantID
}

// TestLinkCodeOverExistingNeedsAdmin: a code for an integration whose app was
// removed can point it at another tenant, so it takes an admin, both when it is
// minted and when it is redeemed. The move is audited.
func TestLinkCodeOverExistingNeedsAdmin(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, _ := setupService(t)
	conn := newConnection(ctx, t, svc, "acme", testTenantID)
	r.NoError(svc.HandleUninstall(ctx, testTenantID))

	user := seedMember(ctx, t, svc, conn.OrganizationUID, models.MemberRoleUser)
	admin := seedMember(ctx, t, svc, conn.OrganizationUID, models.MemberRoleAdmin)

	_, err := svc.StartLink(ctx, conn.OrganizationUID, conn.UID, user)
	r.ErrorIs(err, installauth.ErrAdminRequired)

	_, err = svc.StartLink(ctx, conn.OrganizationUID, conn.UID, "")
	r.ErrorIs(err, installauth.ErrNotAuthorized)

	stale, err := svc.StartLink(ctx, conn.OrganizationUID, conn.UID, admin)
	r.NoError(err)
	fresh, err := svc.StartLink(ctx, conn.OrganizationUID, conn.UID, admin)
	r.NoError(err)

	setRole := func(role models.MemberRole) {
		member, memberErr := svc.db.GetMemberByUserAndOrg(ctx, admin, conn.OrganizationUID)
		r.NoError(memberErr)
		r.NoError(svc.db.UpdateOrganizationMember(ctx, member.UID, models.OrganizationMemberUpdate{Role: &role}))
	}

	setRole(models.MemberRoleUser)

	_, err = svc.LinkTenant(ctx, stale.Code, messageActivity(otherTenantID, "19:channel-b", ""))
	r.ErrorIs(err, installauth.ErrAdminRequired)
	r.Equal(testTenantID, tenantOf(ctx, t, svc, conn.UID))

	setRole(models.MemberRoleAdmin)

	_, err = svc.LinkTenant(ctx, fresh.Code, messageActivity(otherTenantID, "19:channel-b", ""))
	r.NoError(err)
	r.Equal(otherTenantID, tenantOf(ctx, t, svc, conn.UID))

	events, err := svc.db.ListEvents(ctx, &models.ListEventsFilter{
		OrganizationUID: conn.OrganizationUID,
		EventTypes:      []models.EventType{models.EventTypeIntegrationUpdated},
	})
	r.NoError(err)
	r.Len(events, 1)
	r.Equal(map[string]any{
		"tenant_id": map[string]any{"from": testTenantID, "to": otherTenantID},
	}, events[0].Payload["changes"])
	r.Equal(admin, *events[0].ActorUID)
}

// TestLinkCodeOutlivesAnotherLink: a `user` starts a link, an admin completes it
// with another code. The first code, still valid, must not move the integration,
// neither while it is live nor after the app was removed.
func TestLinkCodeOutlivesAnotherLink(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, _ := setupService(t)

	org := models.NewOrganization("acme", "Acme")
	r.NoError(svc.db.CreateOrganization(ctx, org))

	user := seedMember(ctx, t, svc, org.UID, models.MemberRoleUser)
	admin := seedMember(ctx, t, svc, org.UID, models.MemberRoleAdmin)

	first, err := svc.StartLink(ctx, org.UID, "", user)
	r.NoError(err)

	codes := make([]string, 0, 2)

	for range 2 {
		code, codeErr := generateLinkCode(ctx, svc.db, &linkGrant{
			orgUID: org.UID, connUID: first.ConnectionUID, userUID: user,
		})
		r.NoError(codeErr)

		codes = append(codes, code)
	}

	second, err := svc.StartLink(ctx, org.UID, first.ConnectionUID, admin)
	r.NoError(err)

	_, err = svc.LinkTenant(ctx, second.Code, messageActivity(testTenantID, "19:channel-a", ""))
	r.NoError(err)

	_, err = svc.LinkTenant(ctx, codes[0], messageActivity(otherTenantID, "19:channel-b", ""))
	r.ErrorIs(err, ErrConnectionAlreadyLinked)

	r.NoError(svc.HandleUninstall(ctx, testTenantID))

	_, err = svc.LinkTenant(ctx, codes[1], messageActivity(otherTenantID, "19:channel-b", ""))
	r.ErrorIs(err, installauth.ErrAdminRequired)
	r.Equal(testTenantID, tenantOf(ctx, t, svc, first.ConnectionUID))
}

// TestLinkCommandExplainsRefusal checks what the person typing the code reads.
func TestLinkCommandExplainsRefusal(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, connector := setupService(t)
	conn := newConnection(ctx, t, svc, "acme", testTenantID)
	user := seedMember(ctx, t, svc, conn.OrganizationUID, models.MemberRoleUser)
	grant := &linkGrant{orgUID: conn.OrganizationUID, connUID: conn.UID, userUID: user}
	handler := NewHandler(svc, svc.cfg)

	link := func() {
		code, err := generateLinkCode(ctx, svc.db, grant)
		r.NoError(err)

		activity := messageActivity(otherTenantID, "19:channel-b", "")
		r.NoError(handler.handleLinkCommand(ctx, activity, &ParsedCommand{Args: []string{code}}))
	}

	link()
	r.True(connector.containsText("already connected to another Microsoft 365 tenant"))

	r.NoError(svc.HandleUninstall(ctx, testTenantID))
	link()
	r.True(connector.containsText("Ask an admin of your SolidPing organization"))
}
