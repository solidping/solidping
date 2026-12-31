package auth

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestServiceAccountRefusedAtEveryLoginPath: neither the user of an AI agent
// (spec 2026-12-11-12) nor the one of an identity provider (spec 2026-12-30-03)
// ever gets a session, whatever path a person signs in by.
func TestServiceAccountRefusedAtEveryLoginPath(t *testing.T) {
	t.Parallel()

	for name, build := range map[string]func(orgUID, integrationUID string) *models.User{
		"AI agent": func(_, integrationUID string) *models.User {
			agent := models.NewUser("agent-x@agents.solidping.invalid")
			agent.AgentIntegrationUID = &integrationUID

			return agent
		},
		"identity provider": func(orgUID, _ string) *models.User {
			return models.NewServiceAccount(orgUID, models.ServiceAccountSCIM, "Identity provider (SCIM)")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireNeverSignsIn(t, build)
		})
	}
}

func requireNeverSignsIn(t *testing.T, build func(orgUID, integrationUID string) *models.User) {
	t.Helper()

	r := require.New(t)

	svc, dbSvc, ctx := setupAuthTestServiceWithConfig(t, "http://127.0.0.1:4000")

	org := models.NewOrganization("acme", "Acme")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	integration := models.NewIntegration(org.UID, models.ConnectionTypeA2A, "Triage bot")
	r.NoError(dbSvc.CreateChannel(ctx, integration))

	account := build(org.UID, integration.UID)
	r.NoError(dbSvc.CreateUser(ctx, account))
	r.NoError(dbSvc.CreateOrganizationMember(ctx,
		models.NewOrganizationMember(org.UID, account.UID, models.MemberRoleViewer)))

	// Positive control: a person with the same membership signs in.
	person := models.NewUser("person@acme.test")
	r.NoError(dbSvc.CreateUser(ctx, person))
	r.NoError(dbSvc.CreateOrganizationMember(ctx,
		models.NewOrganizationMember(org.UID, person.UID, models.MemberRoleAdmin)))

	_, err := svc.GenerateTokensForOAuth(ctx, person, org, string(models.MemberRoleAdmin), "", Context{})
	r.NoError(err)

	// Password.
	_, err = svc.Login(ctx, org.Slug, account.Email, "anything-at-all", Context{})
	r.ErrorIs(err, ErrInvalidCredentials)

	// SSO and OAuth providers.
	_, err = svc.GenerateTokensForOAuth(ctx, account, org, string(models.MemberRoleViewer), "", Context{})
	r.ErrorIs(err, ErrServiceAccount)

	// Password, passkey and registration logins share completeLogin.
	_, err = svc.completeLogin(ctx, account, org, string(models.MemberRoleViewer), LoginActionNoOrg, nil,
		AuthMethodPassword, Context{})
	r.ErrorIs(err, ErrServiceAccount)

	// The second factor and a pending join.
	_, err = svc.completeLoginAfter2FA(ctx, account, org.Slug, string(models.MemberRoleViewer),
		AuthMethodPassword, freshSignIn(AuthMethodPassword, true), Context{})
	r.ErrorIs(err, ErrServiceAccount)
	_, err = svc.completePendingLogin(ctx, org, account, AuthMethodOAuth)
	r.ErrorIs(err, ErrServiceAccount)

	// Switching organization mints a session too.
	_, err = svc.SwitchOrg(ctx, account.UID, org.Slug, Context{})
	r.ErrorIs(err, ErrServiceAccount)

	// Invitation.
	invite, err := svc.CreateInvitation(ctx, org.Slug, person.UID, InviteRequest{
		Email: account.Email, Role: string(models.MemberRoleUser), ExpiresIn: "24h", App: "dash0",
	})
	r.NoError(err)
	_, err = svc.AcceptInvite(ctx, AcceptInviteRequest{Token: invite.Token}, account.UID)
	r.ErrorIs(err, ErrServiceAccount)

	// Password reset: answered as for an unknown address, nothing sent.
	resp, err := svc.RequestPasswordReset(ctx, RequestPasswordResetRequest{Email: account.Email}, "")
	r.NoError(err)
	r.NotEmpty(resp.Message)
	entries, err := dbSvc.ListStateEntries(ctx, nil, "password_reset:")
	r.NoError(err)
	r.Empty(entries)
}

func TestKnowledgeWriteScopeNeedsRead(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	// A knowledge:write token goes with mcp:read only.
	r.NoError(ValidatePATScopes([]string{"mcp:read", ScopeKnowledgeWrite}))
	r.ErrorIs(ValidatePATScopes([]string{ScopeKnowledgeWrite}), ErrInvalidScope)
	r.ErrorIs(ValidatePATScopes([]string{"mcp", "mcp:read", ScopeKnowledgeWrite}), ErrInvalidScope)
}
