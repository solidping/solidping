package dbcontract

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// runSCIM pins the SCIM store (spec 2026-12-30-03): the connection upsert, the
// users that outlive their deletion, the roles of the SCIM teams, and what a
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

	_, err := svc.GetSCIMConnection(ctx, org.UID)
	must.ErrorIs(err, sql.ErrNoRows)

	for _, hash := range []string{"first", "second"} {
		must.NoError(svc.SetSCIMConnection(ctx, &models.SCIMConnection{
			OrganizationUID: org.UID, TokenHash: hash, CreatedByUID: &account.UID, CreatedAt: now, UpdatedAt: now,
		}))
	}

	must.NoError(svc.TouchSCIMConnection(ctx, org.UID, now))

	conn, err := svc.GetSCIMConnection(ctx, org.UID)
	must.NoError(err)
	must.Equal("second", conn.TokenHash)
	must.NotNil(conn.LastUsedAt)

	scimUser := scimUsers(t, fix, org, account)
	scimTeams(t, fix, org, account)

	must.NoError(svc.DeleteSCIMConnection(ctx, org.UID))

	_, err = svc.GetSCIMConnection(ctx, org.UID)
	must.ErrorIs(err, sql.ErrNoRows)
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

	members := func() int {
		list, listErr := svc.ListTeamMembers(ctx, org.UID, "")
		must.NoError(listErr)

		return len(list)
	}

	must.NoError(svc.RemoveUserFromTeams(ctx, org.UID, account.UID, false))
	must.Equal(1, members(), "the SCIM team keeps them")
	must.NoError(svc.RemoveUserFromTeams(ctx, org.UID, account.UID, true))
	must.Equal(0, members())

	none := models.MemberRole("")
	must.NoError(svc.UpdateTeam(ctx, managed.UID, &models.TeamUpdate{SCIMRole: &none}))

	got, err = svc.GetTeam(ctx, org.UID, managed.UID)
	must.NoError(err)
	must.Nil(got.SCIMRole)
}
