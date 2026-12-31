package dbcontract

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// runSCIM pins the SCIM store (spec 2026-12-30-03): the service account of the
// identity provider and its tokens, the users that outlive their deletion, the roles of the SCIM teams, and what a
// disconnection leaves behind.
func runSCIM(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	org := models.NewOrganization("scim-org", "SCIM Org")
	must.NoError(svc.CreateOrganization(ctx, org))

	account := models.NewUser("scim-alice@acme.com")
	must.NoError(svc.CreateUser(ctx, account))

	source := models.MemberRoleSourceSCIM
	now := time.Now()
	member := models.NewOrganizationMember(org.UID, account.UID, models.MemberRoleUser)
	member.RoleSource = &source
	member.JoinedAt = &now
	must.NoError(svc.CreateOrganizationMember(ctx, member))

	service := scimAccount(t, fix, org, account)
	scimUser := scimUsers(t, fix, org, account)
	scimTeams(t, fix, org, account)

	must.NoError(svc.DisconnectSCIM(ctx, org.UID))

	_, err := svc.GetSCIMAccount(ctx, org.UID)
	must.ErrorIs(err, sql.ErrNoRows)
	_, err = svc.GetUser(ctx, service.UID)
	must.ErrorIs(err, sql.ErrNoRows)
	_, err = svc.GetUserTokenByToken(ctx, "scim-token-1")
	must.ErrorIs(err, sql.ErrNoRows)

	named, err := svc.GetServiceAccount(ctx, service.UID)
	must.NoError(err, "the audit log still names it")
	must.Equal(service.Name, named.Name)

	// The organization can connect an identity provider again.
	must.NoError(svc.CreateUser(ctx, models.NewServiceAccount(org.UID, models.ServiceAccountSCIM, "Second")))

	_, err = svc.GetSCIMUserByAccount(ctx, org.UID, account.UID)
	must.ErrorIs(err, sql.ErrNoRows)
	_, err = svc.GetSCIMUser(ctx, org.UID, scimUser.UID)
	must.ErrorIs(err, sql.ErrNoRows)

	kept, err := svc.GetMemberByUserAndOrg(ctx, account.UID, org.UID)
	must.NoError(err)
	must.Nil(kept.RoleSource)

	team, err := svc.GetTeam(ctx, org.UID, "scim-ops")
	must.NoError(err)
	must.False(team.SCIMManaged)
	must.Nil(team.SCIMRole)
	must.Nil(team.SCIMExternalID)
}

func scimUsers(t *testing.T, fix *fixture, org *models.Organization, account *models.User) *models.SCIMUser {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc
	externalID := "00u1"

	user := models.NewSCIMUser(org.UID, account.UID, "Scim-Alice@acme.com")
	user.ExternalID = &externalID
	user.Attributes = models.SCIMUserAttributes{GivenName: "Alice", Email: "scim-alice@acme.com"}
	must.NoError(svc.SaveSCIMUser(ctx, user))

	filters := []db.SCIMUserFilter{{}, {UserName: "scim-alice@ACME.com"}, {ExternalID: externalID}}
	for i := range filters {
		found, err := svc.ListSCIMUsers(ctx, org.UID, filters[i])
		must.NoError(err)
		must.Len(found, 1)
		must.Equal(user.Attributes, found[0].Attributes)
	}

	none, err := svc.ListSCIMUsers(ctx, fix.org.UID, db.SCIMUserFilter{})
	must.NoError(err)
	must.Empty(none, "users belong to one organization")

	_, err = svc.GetSCIMUser(ctx, org.UID, "not-a-uid")
	must.ErrorIs(err, sql.ErrNoRows)

	must.NoError(db.CheckNotDeprovisioned(ctx, svc, org.UID, account))

	user.Active = false
	must.NoError(svc.SaveSCIMUser(ctx, user))
	must.ErrorIs(db.CheckNotDeprovisioned(ctx, svc, org.UID, account), db.ErrDeprovisioned)

	got, err := svc.GetSCIMUser(ctx, org.UID, user.UID)
	must.NoError(err)
	must.False(got.Active)

	deletedAt := time.Now()
	user.Active, user.DeletedAt = true, &deletedAt
	must.NoError(svc.SaveSCIMUser(ctx, user))

	_, err = svc.GetSCIMUser(ctx, org.UID, user.UID)
	must.ErrorIs(err, sql.ErrNoRows)
	must.ErrorIs(db.CheckNotDeprovisioned(ctx, svc, org.UID, account), db.ErrDeprovisioned)

	user.DeletedAt = nil
	must.NoError(svc.SaveSCIMUser(ctx, user))
	must.NoError(db.CheckNotDeprovisioned(ctx, svc, org.UID, account))

	return user
}

func scimTeams(t *testing.T, fix *fixture, org *models.Organization, account *models.User) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	managed := models.NewTeam(org.UID, "Ops", "scim-ops")
	managed.SCIMManaged = true
	byHand := models.NewTeam(org.UID, "By hand", "scim-by-hand")

	for _, team := range []*models.Team{managed, byHand} {
		must.NoError(svc.CreateTeam(ctx, team))

		added, err := svc.AddTeamMember(ctx, models.NewTeamMember(org.UID, team.UID, account.UID))
		must.NoError(err)
		must.True(added)
	}

	roles, err := svc.SCIMRolesOfMember(ctx, org.UID, account.UID)
	must.NoError(err)
	must.Empty(roles)

	role, externalID := models.MemberRoleAdmin, "g1"
	must.NoError(svc.UpdateTeam(ctx, managed.UID, &models.TeamUpdate{SCIMRole: &role, SCIMExternalID: &externalID}))

	got, err := svc.GetTeam(ctx, org.UID, managed.UID)
	must.NoError(err)
	must.True(got.SCIMManaged)
	must.Equal("g1", *got.SCIMExternalID)

	roles, err = svc.SCIMRolesOfMember(ctx, org.UID, account.UID)
	must.NoError(err)
	must.Equal([]models.MemberRole{models.MemberRoleAdmin}, roles)

	// One team made by hand, one managed over SCIM.
	for _, want := range []int{2, 0} {
		list, listErr := svc.ListTeamMembers(ctx, org.UID, "")
		must.NoError(listErr)
		must.Len(list, want)

		left, leaveErr := svc.RemoveUserFromTeams(ctx, org.UID, account.UID)
		must.NoError(leaveErr)
		must.Len(left, want, "it names the teams the person left")
	}

	none := models.MemberRole("")
	must.NoError(svc.UpdateTeam(ctx, managed.UID, &models.TeamUpdate{SCIMRole: &none}))

	got, err = svc.GetTeam(ctx, org.UID, managed.UID)
	must.NoError(err)
	must.Nil(got.SCIMRole)
}

// scimAccount creates the service account of the organization's identity
// provider, with one token.
func scimAccount(t *testing.T, fix *fixture, org *models.Organization, person *models.User) *models.User {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	_, err := svc.GetSCIMAccount(ctx, org.UID)
	must.ErrorIs(err, sql.ErrNoRows)

	service := models.NewServiceAccount(org.UID, models.ServiceAccountSCIM, "Identity provider")
	must.NoError(svc.CreateUser(ctx, service))
	must.Error(svc.CreateUser(ctx, models.NewServiceAccount(org.UID, models.ServiceAccountSCIM, "Second")),
		"an organization has one identity provider")

	got, err := svc.GetSCIMAccount(ctx, org.UID)
	must.NoError(err)
	must.Equal(service.UID, got.UID)
	must.True(got.IsServiceAccount())
	must.False(got.IsAgent())

	_, err = svc.GetServiceAccount(ctx, person.UID)
	must.ErrorIs(err, sql.ErrNoRows, "a person is not a service account")

	must.NoError(svc.CreateUserToken(ctx,
		models.NewUserToken(service.UID, &org.UID, "scim-token-1", models.TokenTypeSCIM)))

	token, err := svc.GetUserTokenByToken(ctx, "scim-token-1")
	must.NoError(err)
	must.Equal(models.TokenTypeSCIM, token.Type)

	return service
}

const (
	bobLogin = "bob.login@acme.com"
	bobMail  = "bob.mail@acme.com"
	bobNew   = "bob.new@acme.com"
)

// runSCIMAddresses pins what recognizes a removed person under a new account
// (spec 2026-12-31-04).
func runSCIMAddresses(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	org := models.NewOrganization("scim-addresses", "SCIM addresses")
	must.NoError(svc.CreateOrganization(ctx, org))

	account := models.NewUser("Bob.Login@acme.com")
	must.NoError(svc.CreateUser(ctx, account))

	record := models.NewSCIMUser(org.UID, account.UID, "Bob+upn@acme.com")
	record.Attributes.Email = bobMail
	must.NoError(svc.SaveSCIMUser(ctx, record))
	must.Equal([]string{bobLogin, bobMail, "bob@acme.com"}, scimAddressesOf(t, fix, record))

	// While the person is active, an address they lost names them no more, and an
	// opaque userName is no address.
	record.UserName = "00u2bob"
	must.NoError(svc.SaveSCIMUser(ctx, record))
	must.Equal([]string{bobLogin, bobMail}, scimAddressesOf(t, fix, record))
	must.NoError(checkSCIMAddress(t, fix, org.UID, bobMail))

	// Once removed, every address stays.
	record.Active, record.Attributes.Email = false, ""
	must.NoError(svc.SaveSCIMUser(ctx, record))

	for _, address := range []string{bobMail, " BOB.mail+x@ACME.com ", bobLogin} {
		must.ErrorIs(checkSCIMAddress(t, fix, org.UID, address), db.ErrDeprovisioned, address)
		must.NoError(checkSCIMAddress(t, fix, fix.org.UID, address), "another organization")
	}

	for _, address := range []string{"", record.UserName, "bobmail@acme.com", "bob@acme.com"} {
		must.NoError(checkSCIMAddress(t, fix, org.UID, address), address)
	}

	scimAddressBackfill(t, fix, record)
	scimAddressAfterDeletion(t, fix, record)
	scimAddressPrecedence(t, fix, org)

	// Disconnecting forgets the people the identity provider removed.
	must.NoError(svc.DisconnectSCIM(ctx, org.UID))
	must.Empty(scimAddressesOf(t, fix, record))
	must.NoError(checkSCIMAddress(t, fix, org.UID, bobLogin))
}

// checkSCIMAddress runs the check for somebody who has no account yet.
func checkSCIMAddress(t *testing.T, fix *fixture, orgUID, address string) error {
	t.Helper()

	return db.CheckNotDeprovisioned(t.Context(), fix.svc, orgUID, &models.User{Email: address})
}

func scimAddressesOf(t *testing.T, fix *fixture, record *models.SCIMUser) []string {
	t.Helper()

	var addresses []string

	require.NoError(t, fix.svc.DB().NewSelect().Model((*models.SCIMUserAddress)(nil)).Column("address").
		Where("scim_user_uid = ?", record.UID).Order("address").Scan(t.Context(), &addresses))

	return addresses
}

// scimAddressBackfill: a record saved before the addresses were kept gets them,
// and the second run changes nothing.
func scimAddressBackfill(t *testing.T, fix *fixture, record *models.SCIMUser) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)

	_, err := fix.svc.DB().NewDelete().Model((*models.SCIMUserAddress)(nil)).
		Where("scim_user_uid = ?", record.UID).Exec(ctx)
	must.NoError(err)
	must.NoError(checkSCIMAddress(t, fix, record.OrganizationUID, bobLogin))

	for range 2 {
		must.NoError(db.BackfillSCIMAddresses(ctx, fix.svc.DB()))
		must.Equal([]string{bobLogin}, scimAddressesOf(t, fix, record))
	}

	must.ErrorIs(checkSCIMAddress(t, fix, record.OrganizationUID, bobLogin), db.ErrDeprovisioned)
}

// scimAddressAfterDeletion: the address an account had when it was deleted is
// kept, and its placeholder is not.
func scimAddressAfterDeletion(t *testing.T, fix *fixture, record *models.SCIMUser) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	changed := bobNew

	must.NoError(fix.svc.UpdateUser(ctx, record.UserUID, &models.UserUpdate{Email: &changed}))
	must.NoError(fix.svc.AnonymizeUser(ctx, record.UserUID, time.Now()))
	must.NoError(fix.svc.SaveSCIMUser(ctx, record))
	must.Equal([]string{bobLogin, bobNew}, scimAddressesOf(t, fix, record))
}

// scimAddressPrecedence: an active record wins over a removed one with the same
// address, except over the own record of a removed account.
func scimAddressPrecedence(t *testing.T, fix *fixture, org *models.Organization) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	again := models.NewUser(bobNew)
	must.NoError(svc.CreateUser(ctx, again))
	must.ErrorIs(db.CheckNotDeprovisioned(ctx, svc, org.UID, again), db.ErrDeprovisioned)

	must.NoError(svc.SaveSCIMUser(ctx, models.NewSCIMUser(org.UID, again.UID, bobNew)))
	must.NoError(db.CheckNotDeprovisioned(ctx, svc, org.UID, again))
	must.NoError(checkSCIMAddress(t, fix, org.UID, bobNew))

	removed := models.NewUser("bob.new+taken@acme.com")
	must.NoError(svc.CreateUser(ctx, removed))

	record := models.NewSCIMUser(org.UID, removed.UID, "00u3")
	record.Active = false
	must.NoError(svc.SaveSCIMUser(ctx, record))
	must.ErrorIs(db.CheckNotDeprovisioned(ctx, svc, org.UID, removed), db.ErrDeprovisioned)
}
