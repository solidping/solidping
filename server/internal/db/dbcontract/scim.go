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

	must.NoError(db.CheckNotDeprovisioned(ctx, svc, org.UID, account.UID))

	user.Active = false
	must.NoError(svc.SaveSCIMUser(ctx, user))
	must.ErrorIs(db.CheckNotDeprovisioned(ctx, svc, org.UID, account.UID), db.ErrDeprovisioned)

	got, err := svc.GetSCIMUser(ctx, org.UID, user.UID)
	must.NoError(err)
	must.False(got.Active)

	deletedAt := time.Now()
	user.Active, user.DeletedAt = true, &deletedAt
	must.NoError(svc.SaveSCIMUser(ctx, user))

	_, err = svc.GetSCIMUser(ctx, org.UID, user.UID)
	must.ErrorIs(err, sql.ErrNoRows)
	must.ErrorIs(db.CheckNotDeprovisioned(ctx, svc, org.UID, account.UID), db.ErrDeprovisioned)

	user.DeletedAt = nil
	must.NoError(svc.SaveSCIMUser(ctx, user))
	must.NoError(db.CheckNotDeprovisioned(ctx, svc, org.UID, account.UID))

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
