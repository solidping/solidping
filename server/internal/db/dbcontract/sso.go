package dbcontract

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// runSSO pins the store of the OpenID Connect providers (spec 2026-12-31-01):
// one organization per verified domain, one connection per organization and one
// for the server, links by connection, and the cap on the refusals.
func runSSO(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	org := models.NewOrganization("sso-org", "SSO Org")
	other := models.NewOrganization("sso-other", "Other")
	must.NoError(svc.CreateOrganization(ctx, org))
	must.NoError(svc.CreateOrganization(ctx, other))

	orgDomains(t, fix, org, other)
	mailDomainUsers(t, fix)
	orgConnections(t, fix, org, other)
	serverConnection(t, fix)
}

// mailDomainUsers pins which accounts are on a mail domain.
func mailDomainUsers(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	for _, address := range []string{
		"bob@mail-domain.test", "Alice@Mail-Domain.test", "eve@sub.mail-domain.test", "eve@evilmail-domain.test",
		"eve@mail-domain.test.evil.test", "eve@mailxdomain.test", "zoe@mail_domain.test", "li@müller.test",
	} {
		must.NoError(svc.CreateUser(ctx, models.NewUser(address)))
	}

	gone := models.NewUser("gone@mail-domain.test")
	must.NoError(svc.CreateUser(ctx, gone))
	must.NoError(svc.DeleteUser(ctx, gone.UID))

	list := func(names ...string) []string {
		users, err := svc.ListUsersByMailDomain(ctx, names)
		must.NoError(err)

		addresses := make([]string, 0, len(users))
		for _, user := range users {
			addresses = append(addresses, strings.ToLower(user.Email))
		}

		slices.Sort(addresses)

		return addresses
	}

	must.Equal([]string{"alice@mail-domain.test", "bob@mail-domain.test"}, list("mail-domain.test"))
	must.Equal([]string{"zoe@mail_domain.test"}, list("mail_domain.test"))
	must.Equal([]string{"li@müller.test"}, list("xn--mller-kva.test", "müller.test"))
	must.Empty(list())
	must.Empty(list("nobody.test"))
}

// serverConnection pins the connection without an organization.
func serverConnection(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	_, err := svc.GetSSOConnection(ctx, "")
	must.ErrorIs(err, sql.ErrNoRows, "the connection of an organization is not the one of the server")

	secret := "sealed"
	connection := models.NewSSOConnection("", "Keycloak")
	connection.Settings = &models.SSOSettings{Issuer: "https://sso.acme.com", SuperAdminGroups: "ops"}
	connection.ClientSecret = &secret
	must.NoError(svc.SaveSSOConnection(ctx, connection))
	must.True(db.IsUniqueViolation(svc.SaveSSOConnection(ctx, models.NewSSOConnection("", "Second"))))

	got, err := svc.GetSSOConnection(ctx, "")
	must.NoError(err)
	must.Nil(got.OrganizationUID)
	must.Empty(got.OrgUID())
	must.Equal(connection.Settings, got.Settings)

	active, err := svc.ListActiveSSOConnections(ctx)
	must.NoError(err)
	must.True(slices.ContainsFunc(active, func(c *models.SSOConnection) bool { return c.UID == connection.UID }))

	must.NoError(svc.DeleteSSOConnection(ctx, connection.UID))

	serverLinks(t, fix)

	admin := models.NewUser("sso-admin@acme.com")
	must.NoError(svc.CreateUser(ctx, admin))

	isAdmin := true
	must.NoError(svc.UpdateUser(ctx, admin.UID, &models.UserUpdate{SuperAdmin: &isAdmin}))

	admins, err := svc.ListSuperAdmins(ctx)
	must.NoError(err)
	must.True(slices.ContainsFunc(admins, func(user *models.User) bool { return user.UID == admin.UID }))
}

// serverLinks pins what becomes of the accounts linked to the provider of the
// server before it had a connection.
func serverLinks(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc
	start := time.Now().Add(-time.Hour)

	link := func(address, subject string, kind models.ProviderType, minutes int) *models.User {
		user, err := svc.GetUserByEmail(ctx, address)
		if err != nil {
			user = models.NewUser(address)
			must.NoError(svc.CreateUser(ctx, user))
		}

		provider := models.NewUserProvider(user.UID, kind, subject)
		provider.CreatedAt = start.Add(time.Duration(minutes) * time.Minute)
		must.NoError(svc.CreateUserProvider(ctx, provider))

		return user
	}

	carol := link("sso-carol@acme.com", "carol-old", models.ProviderTypeOIDC, 1)
	link("sso-carol@acme.com", "carol-new", models.ProviderTypeOIDC, 2)
	link("sso-dave@acme.com", "dave", models.ProviderTypeGitHub, 3)
	gone := link("sso-gone@acme.com", "gone", models.ProviderTypeOIDC, 4)
	must.NoError(svc.DeleteUser(ctx, gone.UID))

	connection, err := svc.EnsureServerSSOConnection(ctx, models.NewSSOConnection("", "Keycloak"))
	must.NoError(err)
	must.Empty(connection.OrgUID())

	identities, err := svc.ListSSOIdentities(ctx, connection.UID)
	must.NoError(err)
	must.Len(identities, 1, "one link per account, none for a deleted account nor another provider")
	must.Equal(carol.UID, identities[0].UserUID)
	must.Equal("carol-new", identities[0].Subject)
	must.Equal(carol.Email, identities[0].Email)

	link("sso-erin@acme.com", "erin", models.ProviderTypeOIDC, 5)

	again, err := svc.EnsureServerSSOConnection(ctx, models.NewSSOConnection("", "Other"))
	must.NoError(err)
	must.Equal(connection.UID, again.UID)
	must.Equal("Keycloak", again.Name)

	identities, err = svc.ListSSOIdentities(ctx, connection.UID)
	must.NoError(err)
	must.Len(identities, 1, "the links are only copied once")

	must.NoError(svc.DeleteSSOConnection(ctx, connection.UID))
}

func orgDomains(t *testing.T, fix *fixture, org, other *models.Organization) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc
	now := time.Now()

	mine := models.NewOrgDomain(org.UID, "sso.acme.com", "token-1")
	theirs := models.NewOrgDomain(other.UID, "sso.acme.com", "token-2")
	must.NoError(svc.SaveOrgDomain(ctx, mine))
	must.NoError(svc.SaveOrgDomain(ctx, theirs), "two organizations can claim a domain until one proves it")
	must.True(db.IsUniqueViolation(svc.SaveOrgDomain(ctx, models.NewOrgDomain(org.UID, "sso.acme.com", "token-3"))))

	_, err := svc.GetVerifiedOrgDomain(ctx, "sso.acme.com")
	must.ErrorIs(err, sql.ErrNoRows)

	found := models.OrgDomainFound
	mine.VerifiedAt, mine.ManagedAt, mine.LastCheckedAt, mine.LastCheckResult = &now, &now, &now, &found
	must.NoError(svc.SaveOrgDomain(ctx, mine))

	theirs.VerifiedAt = &now
	must.True(db.IsUniqueViolation(svc.SaveOrgDomain(ctx, theirs)), "one organization per verified domain")

	got, err := svc.GetVerifiedOrgDomain(ctx, "sso.acme.com")
	must.NoError(err)
	must.Equal(mine.UID, got.UID)
	must.NotNil(got.ManagedAt)
	must.Equal(models.OrgDomainFound, *got.LastCheckResult)

	must.NoError(svc.ReleaseOrgDomain(ctx, "sso.acme.com", other.UID))
	must.NoError(svc.SaveOrgDomain(ctx, theirs))

	got, err = svc.GetOrgDomain(ctx, org.UID, mine.UID)
	must.NoError(err)
	must.Nil(got.VerifiedAt)
	must.Nil(got.ManagedAt)

	_, err = svc.GetOrgDomain(ctx, other.UID, mine.UID)
	must.ErrorIs(err, sql.ErrNoRows, "a domain belongs to one organization")
	_, err = svc.GetOrgDomain(ctx, org.UID, "not-a-uid")
	must.ErrorIs(err, sql.ErrNoRows)

	orgDomainsEnd(t, fix, mine, other)
}

func orgDomainsEnd(t *testing.T, fix *fixture, mine *models.OrgDomain, other *models.Organization) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	verified, err := svc.ListVerifiedOrgDomains(ctx)
	must.NoError(err)
	must.Len(verified, 1)

	must.NoError(svc.DeleteOrganization(ctx, other.UID))
	_, err = svc.GetVerifiedOrgDomain(ctx, "sso.acme.com")
	must.ErrorIs(err, sql.ErrNoRows, "a deleted organization holds no domain")

	must.NoError(svc.DeleteOrgDomain(ctx, mine.UID))

	left, err := svc.ListOrgDomains(ctx, mine.OrganizationUID)
	must.NoError(err)
	must.Empty(left)
}

func orgConnections(t *testing.T, fix *fixture, org, other *models.Organization) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	_, err := svc.GetSSOConnection(ctx, org.UID)
	must.ErrorIs(err, sql.ErrNoRows)

	connection := models.NewSSOConnection(org.UID, "Okta")
	connection.DraftSettings = &models.SSOSettings{Preset: "okta", Issuer: "https://acme.okta.com", ClientID: "client"}
	must.NoError(svc.SaveSSOConnection(ctx, connection))
	must.True(db.IsUniqueViolation(svc.SaveSSOConnection(ctx, models.NewSSOConnection(org.UID, "Second"))))

	got, err := svc.GetSSOConnection(ctx, org.UID)
	must.NoError(err)
	must.False(got.Active())
	must.Nil(got.Settings)
	must.Equal(connection.DraftSettings, got.DraftSettings)

	active, err := svc.ListActiveSSOConnections(ctx)
	must.NoError(err)
	must.Empty(active)

	secret := "sealed"
	connection.Settings, connection.ClientSecret, connection.DraftSettings = connection.DraftSettings, &secret, nil
	connection.JoinRole, connection.JoinMode = models.MemberRoleViewer, models.SSOJoinApproval
	connection.ProviderTwoFactor = true
	must.NoError(svc.SaveSSOConnection(ctx, connection))

	got, err = svc.GetSSOConnectionByUID(ctx, connection.UID)
	must.NoError(err)
	must.True(got.Active())
	must.Nil(got.DraftSettings)
	must.Equal(models.MemberRoleViewer, got.JoinRole)
	must.Equal(models.SSOJoinApproval, got.JoinMode)
	must.True(got.ProviderTwoFactor)

	_, err = svc.GetSSOConnectionByUID(ctx, "not-a-uid")
	must.ErrorIs(err, sql.ErrNoRows)

	active, err = svc.ListActiveSSOConnections(ctx)
	must.NoError(err)
	must.Len(active, 1)

	orgConnectionLinks(t, fix, connection, other)
}

func orgConnectionLinks(t *testing.T, fix *fixture, connection *models.SSOConnection, other *models.Organization) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	second := models.NewSSOConnection(other.UID, "Entra ID")
	must.NoError(svc.SaveSSOConnection(ctx, second))

	orgIdentities(t, fix, connection, second)
	orgRefusals(t, fix, connection)
	userAccess(t, fix, second)

	must.NoError(svc.DeleteSSOConnection(ctx, connection.UID))

	identities, err := svc.ListSSOIdentities(ctx, connection.UID)
	must.NoError(err)
	must.Empty(identities, "the links go with their connection")
}

func orgIdentities(t *testing.T, fix *fixture, connection, second *models.SSOConnection) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	alice := models.NewUser("sso-alice@acme.com")
	bob := models.NewUser("sso-bob@acme.com")
	must.NoError(svc.CreateUser(ctx, alice))
	must.NoError(svc.CreateUser(ctx, bob))

	link := models.NewSSOIdentity(connection.UID, alice.UID, "sub-1", alice.Email)
	must.NoError(svc.SaveSSOIdentity(ctx, link))
	must.NoError(svc.SaveSSOIdentity(ctx, models.NewSSOIdentity(second.UID, bob.UID, "sub-1", bob.Email)),
		"the same sub at two providers is two people")
	must.True(db.IsUniqueViolation(
		svc.SaveSSOIdentity(ctx, models.NewSSOIdentity(connection.UID, bob.UID, "sub-1", bob.Email))))
	must.True(db.IsUniqueViolation(
		svc.SaveSSOIdentity(ctx, models.NewSSOIdentity(connection.UID, alice.UID, "sub-2", alice.Email))))

	link.Email = "sso-alice-married@acme.com"
	must.NoError(svc.SaveSSOIdentity(ctx, link))

	got, err := svc.GetSSOIdentity(ctx, connection.UID, "sub-1")
	must.NoError(err)
	must.Equal(alice.UID, got.UserUID)
	must.Equal(link.Email, got.Email)
	must.Nil(got.ConfirmedAt)

	mine, err := svc.ListSSOIdentitiesByUsers(ctx, []string{bob.UID})
	must.NoError(err)
	must.Len(mine, 1)
	must.Equal(second.UID, mine[0].ConnectionUID)
	must.Equal(second.Name, mine[0].Connection.Name)
	must.Equal(second.OrganizationUID, mine[0].Connection.OrganizationUID)
	must.Nil(mine[0].Connection.Settings, "never read with the links")
	must.Equal(models.SignInMethodOrgOIDC, mine[0].SignInMethod())

	confirmedIdentity(t, svc, second, alice)

	none, err := svc.ListSSOIdentitiesByUsers(ctx, nil)
	must.NoError(err)
	must.Empty(none)

	must.NoError(svc.DeleteSSOIdentities(ctx, second.UID, alice.UID))
	left, err := svc.ListSSOIdentities(ctx, second.UID)
	must.NoError(err)
	must.Len(left, 1, "only the links of that account")
	must.NoError(svc.DeleteSSOIdentities(ctx, second.UID, ""))
	_, err = svc.GetSSOIdentity(ctx, second.UID, "sub-1")
	must.ErrorIs(err, sql.ErrNoRows)
}

// confirmedIdentity checks that a link its holder confirmed stays confirmed at
// the next sign-in.
func confirmedIdentity(t *testing.T, svc db.Service, connection *models.SSOConnection, user *models.User) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)

	confirmed := models.NewSSOIdentity(connection.UID, user.UID, "sub-3", user.Email)
	confirmed.ConfirmedAt = new(time.Now().Truncate(time.Second))
	must.NoError(svc.SaveSSOIdentity(ctx, confirmed))

	for range 2 {
		got, err := svc.GetSSOIdentity(ctx, connection.UID, "sub-3")
		must.NoError(err)
		must.NotNil(got.ConfirmedAt)
		must.WithinDuration(*confirmed.ConfirmedAt, *got.ConfirmedAt, 0)

		got.LastSignInAt = time.Now()
		must.NoError(svc.SaveSSOIdentity(ctx, got))
	}
}

func orgRefusals(t *testing.T, fix *fixture, connection *models.SSOConnection) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc
	start := time.Now()

	for i := range db.SSORefusalsKept + 3 {
		refusal := models.NewSSORefusal(connection.UID, fmt.Sprintf("REF-%02d", i), "EMAIL_MISSING", "", "")
		refusal.CreatedAt = start.Add(time.Duration(i) * time.Second)
		must.NoError(svc.AddSSORefusal(ctx, refusal))
	}

	refusals, err := svc.ListSSORefusals(ctx, connection.UID)
	must.NoError(err)
	must.Len(refusals, db.SSORefusalsKept)
	must.Equal("REF-22", refusals[0].Reference)
	must.Equal("REF-03", refusals[len(refusals)-1].Reference)
	must.Nil(refusals[0].Email)

	must.NoError(svc.DeleteSSORefusal(ctx, refusals[0].UID))
}

func userAccess(t *testing.T, fix *fixture, connection *models.SSOConnection) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	squatted := models.NewUser("Sso-Squatted@acme.com")
	hash := "hash"
	squatted.PasswordHash, squatted.TOTPEnabled = &hash, true
	must.NoError(svc.CreateUser(ctx, squatted))

	add := func(kind, value string) {
		must.NoError(svc.UpsertUserContact(ctx, models.NewUserContact(squatted.UID, fix.org.UID, kind, value, value)))
	}
	add(models.UserContactTypeEmail, "sso-squatted@acme.com")
	add(models.UserContactTypeEmail, "somebody@else.com")

	must.NoError(svc.CreateUserProvider(ctx, models.NewUserProvider(squatted.UID, models.ProviderTypeGitHub, "sso-gh")))
	must.NoError(svc.SaveSSOIdentity(ctx, models.NewSSOIdentity(connection.UID, squatted.UID, "sub-9", squatted.Email)))
	must.NoError(svc.CreateUserToken(ctx,
		models.NewUserToken(squatted.UID, &fix.org.UID, "pat_sso_squatted", models.TokenTypePAT)))

	must.NoError(svc.ResetUserAccess(ctx, squatted.UID, time.Now()))

	user, err := svc.GetUser(ctx, squatted.UID)
	must.NoError(err)
	must.Nil(user.PasswordHash)
	must.False(user.TOTPEnabled)
	must.NotNil(user.EmailVerifiedAt)

	must.Equal(1, pagedBy(t, svc, "sso-squatted@acme.com"), "their own address stays")
	must.Zero(pagedBy(t, svc, "somebody@else.com"))

	providers, err := svc.ListUserProvidersByUser(ctx, squatted.UID)
	must.NoError(err)
	must.Empty(providers)

	links, err := svc.ListSSOIdentitiesByUsers(ctx, []string{squatted.UID})
	must.NoError(err)
	must.Empty(links)

	tokens, err := svc.ListUserTokens(ctx, squatted.UID)
	must.NoError(err)
	must.Empty(tokens)

	must.NoError(svc.ReleaseUserAddress(ctx, squatted.UID, time.Now()))

	user, err = svc.GetUser(ctx, squatted.UID)
	must.NoError(err)
	must.Equal(db.ReleasedUserEmail(squatted.UID), user.Email)
	must.Nil(user.EmailVerifiedAt)

	must.Zero(pagedBy(t, svc, "sso-squatted@acme.com"))
}

// pagedBy counts the accounts an address pages.
func pagedBy(t *testing.T, svc db.Service, address string) int {
	t.Helper()

	contacts, err := svc.ListUserContactsByTypeValue(t.Context(), models.UserContactTypeEmail, address)
	require.NoError(t, err)

	return len(contacts)
}
