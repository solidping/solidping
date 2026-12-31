package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
)

// SCIM provisioning (spec 2026-12-30-03) through the real routes, with the
// requests Okta and Microsoft Entra ID send.

const (
	scimAliceBody = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"alice@acme.com",` +
		`"name":{"givenName":"Alice","familyName":"Martin"},"externalId":"00u1","active":true,` +
		`"emails":[{"primary":true,"value":"alice@acme.com","type":"work"}],"password":"ignored"}`
	oktaDeactivate = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],` +
		`"Operations":[{"op":"replace","value":{"active":false}}]}`
	entraDeactivate = `{"Operations":[{"op":"Replace","path":"active","value":"False"}]}`
	activate        = `{"Operations":[{"op":"replace","path":"active","value":true}]}`
)

// scimEnv is an organization with an owner and a connected identity provider.
type scimEnv struct {
	*teamEnv
	owner      *models.User
	ownerToken string
	token      string
}

func newSCIMEnv(t *testing.T) *scimEnv {
	t.Helper()

	env := &scimEnv{teamEnv: &teamEnv{viewerEnv: newViewerEnv(t)}}
	env.owner = env.newMember("owner@acme.com", models.MemberRoleOwner)
	env.ownerToken = mintTestToken(t, env.server, env.owner.UID, env.org.Slug, string(models.MemberRoleOwner), false)

	env.token, _ = env.newToken(`{"name":"Okta"}`)

	return env
}

// newToken creates a token for the identity provider, and returns it with its uid.
func (e *scimEnv) newToken(body string) (string, string) {
	e.t.Helper()

	status, out := e.call(http.MethodPost, "/scim/tokens", e.ownerToken, body)
	require.Equal(e.t, http.StatusCreated, status, out)

	token, _ := out["token"].(string)
	uid, _ := out["uid"].(string)
	require.True(e.t, strings.HasPrefix(token, "scim_"))

	return token, uid
}

// auditRow is a row of the audit log.
type auditRow struct {
	EventType      string         `json:"eventType"`
	ActorType      string         `json:"actorType"`
	ActorName      string         `json:"actorName"`
	TargetUserName string         `json:"targetUserName"`
	Payload        map[string]any `json:"payload"`
}

// audit returns the events of a type, newest first.
func (e *scimEnv) audit(eventType models.EventType) []auditRow {
	e.t.Helper()

	status, out := e.call(http.MethodGet, "/events?eventType="+string(eventType), e.ownerToken, ``)
	require.Equal(e.t, http.StatusOK, status, out)

	raw, err := json.Marshal(out["data"])
	require.NoError(e.t, err)

	var rows []auditRow

	require.NoError(e.t, json.Unmarshal(raw, &rows))

	return rows
}

func (e *scimEnv) newMember(email string, role models.MemberRole) *models.User {
	e.t.Helper()
	ctx := context.Background()

	user := models.NewUser(email)
	now := time.Now()
	user.EmailVerifiedAt = &now
	require.NoError(e.t, e.server.dbService.CreateUser(ctx, user))

	member := models.NewOrganizationMember(e.org.UID, user.UID, role)
	member.JoinedAt = &now
	require.NoError(e.t, e.server.dbService.CreateOrganizationMember(ctx, member))

	return user
}

// scim sends a request of the identity provider.
func (e *scimEnv) scim(method, path, body string) (int, map[string]any) {
	e.t.Helper()

	return e.call(method, "/scim/v2"+path, e.token, body)
}

func (e *scimEnv) mustSCIM(want int, method, path, body string) map[string]any {
	e.t.Helper()

	status, out := e.scim(method, path, body)
	require.Equalf(e.t, want, status, "%s %s: %v", method, path, out)

	return out
}

// provision creates a user and returns its id.
func (e *scimEnv) provision(email string) string {
	e.t.Helper()

	out := e.mustSCIM(http.StatusCreated, http.MethodPost, "/Users", `{"userName":"`+email+`"}`)
	id, _ := out["id"].(string)
	require.NotEmpty(e.t, id)

	return id
}

// member returns the membership of an address, nil when there is none.
func (e *scimEnv) member(email string) *models.OrganizationMember {
	e.t.Helper()

	user, err := e.server.dbService.GetUserByEmail(context.Background(), email)
	require.NoError(e.t, err)

	member, err := e.server.dbService.GetMemberByUserAndOrg(context.Background(), user.UID, e.org.UID)
	if err != nil {
		return nil
	}

	return member
}

func (e *scimEnv) requireRole(email string, role models.MemberRole) {
	e.t.Helper()

	member := e.member(email)
	require.NotNilf(e.t, member, "%s must be a member", email)
	require.Equal(e.t, role, member.Role, email)
}

func filterPath(resource, filter string) string {
	return resource + "?filter=" + url.QueryEscape(filter)
}

func TestSCIMUserLifecycle(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	ctx := context.Background()
	r := require.New(t)

	// Okta looks for the user before it creates them.
	list := env.mustSCIM(http.StatusOK, http.MethodGet, filterPath("/Users", `userName eq "alice@acme.com"`), ``)
	r.EqualValues(0, list["totalResults"])
	r.Equal([]any{}, list["Resources"])

	created := env.mustSCIM(http.StatusCreated, http.MethodPost, "/Users", scimAliceBody)
	r.Equal("00u1", created["externalId"])
	r.Equal(true, created["active"])
	r.NotContains(created, "password")
	id, _ := created["id"].(string)

	env.requireRole("alice@acme.com", models.MemberRoleUser)
	user, err := env.server.dbService.GetUserByEmail(ctx, "alice@acme.com")
	r.NoError(err)
	r.Equal("Alice Martin", user.Name)
	r.NotNil(user.EmailVerifiedAt)

	// The same person twice, whatever the case.
	conflict := env.mustSCIM(http.StatusConflict, http.MethodPost, "/Users",
		strings.ReplaceAll(scimAliceBody, "alice@acme.com", "Alice@Acme.com"))
	r.Equal("uniqueness", conflict["scimType"])

	list = env.mustSCIM(http.StatusOK, http.MethodGet, filterPath("/Users", `userName eq "ALICE@acme.com"`), ``)
	r.EqualValues(1, list["totalResults"])

	// A session and an API token opened before the removal.
	orgUID := env.org.UID
	pat := models.NewUserToken(user.UID, &orgUID, "pat_alice", models.TokenTypePAT)
	r.NoError(env.server.dbService.CreateUserToken(ctx, pat))

	status, _ := env.call(http.MethodGet, "/checks", "pat_alice", ``)
	r.Equal(http.StatusOK, status)

	out := env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, oktaDeactivate)
	r.Equal(false, out["active"])
	r.Nil(env.member("alice@acme.com"))

	status, _ = env.call(http.MethodGet, "/checks", "pat_alice", ``)
	r.Equal(http.StatusUnauthorized, status, "the API token ends with the access")

	// Again: nothing breaks, and the provider still finds them, inactive.
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, entraDeactivate)
	out = env.mustSCIM(http.StatusOK, http.MethodGet, "/Users/"+id, ``)
	r.Equal(false, out["active"])

	// Nobody lets them back in from SolidPing.
	status, out = env.call(http.MethodPost, "/members", env.ownerToken, `{"email":"alice@acme.com","role":"user"}`)
	r.Equal(http.StatusConflict, status, out)
	r.Equal("MEMBER_DEPROVISIONED", out["code"])

	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, activate)
	env.requireRole("alice@acme.com", models.MemberRoleUser)

	// Deleted, then created again: the same person, the same id.
	env.mustSCIM(http.StatusNoContent, http.MethodDelete, "/Users/"+id, ``)
	r.Nil(env.member("alice@acme.com"))
	env.mustSCIM(http.StatusNotFound, http.MethodGet, "/Users/"+id, ``)
	env.mustSCIM(http.StatusNotFound, http.MethodDelete, "/Users/"+id, ``)

	again := env.mustSCIM(http.StatusCreated, http.MethodPost, "/Users", scimAliceBody)
	r.Equal(id, again["id"])
	env.requireRole("alice@acme.com", models.MemberRoleUser)
}

// TestSCIMLinksExistingMembers: somebody who joined before the identity
// provider keeps their role, and an unverified address is not proof enough.
func TestSCIMLinksExistingMembers(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)

	env.newMember("bob@acme.com", models.MemberRoleAdmin)
	env.provision("bob@acme.com")
	env.requireRole("bob@acme.com", models.MemberRoleAdmin)

	unverified := models.NewUser("mallory@acme.com")
	r.NoError(env.server.dbService.CreateUser(context.Background(), unverified))

	status, out := env.scim(http.MethodPost, "/Users", `{"userName":"mallory@acme.com"}`)
	r.Equal(http.StatusConflict, status, out)
	r.Nil(env.member("mallory@acme.com"))

	status, out = env.scim(http.MethodPost, "/Users", `{"userName":"not-an-address"}`)
	r.Equal(http.StatusBadRequest, status, out)
	r.Equal("invalidValue", out["scimType"])
}

// TestSCIMKeepsTheLastOwner: an identity provider cannot leave the organization
// without anybody to manage it.
func TestSCIMKeepsTheLastOwner(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)
	id := env.provision("owner@acme.com")

	for method, body := range map[string]string{
		http.MethodPatch: oktaDeactivate, http.MethodDelete: ``,
		http.MethodPut: `{"userName":"owner@acme.com","active":false}`,
	} {
		out := env.mustSCIM(http.StatusForbidden, method, "/Users/"+id, body)
		r.Contains(out["detail"], "last owner")
		env.requireRole("owner@acme.com", models.MemberRoleOwner)
	}

	out := env.mustSCIM(http.StatusOK, http.MethodGet, "/Users/"+id, ``)
	r.Equal(true, out["active"], "a refused removal changes nothing")

	env.newMember("second@acme.com", models.MemberRoleOwner)
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, oktaDeactivate)
	r.Nil(env.member("owner@acme.com"))
}

func TestSCIMGroupsGiveTeamsAndRoles(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)
	alice, bob := env.provision("alice@acme.com"), env.provision("bob@acme.com")

	// A team made by hand is none of the identity provider's business.
	env.mustCreate("/teams", env.ownerToken, `{"name":"Platform"}`)

	group := env.mustSCIM(http.StatusCreated, http.MethodPost, "/Groups",
		`{"displayName":"Platform","externalId":"g1","members":[{"value":"`+alice+`"}]}`)
	id, _ := group["id"].(string)
	r.Len(group["members"], 1)

	list := env.mustSCIM(http.StatusOK, http.MethodGet,
		filterPath("/Groups", `displayName eq "Platform"`)+"&excludedAttributes=members", ``)
	r.EqualValues(1, list["totalResults"])
	found, _ := list["Resources"].([]any)[0].(map[string]any)
	r.NotContains(found, "members")

	env.mustSCIM(http.StatusConflict, http.MethodPost, "/Groups", `{"displayName":"platform"}`)

	status, team := env.call(http.MethodGet, "/teams/"+id, env.ownerToken, ``)
	r.Equal(http.StatusOK, status)
	r.Equal(true, team["managedByScim"])
	r.Equal("platform-2", team["slug"])

	// The role of the team is chosen in SolidPing.
	status, team = env.call(http.MethodPatch, "/teams/"+id, env.ownerToken, `{"role":"admin"}`)
	r.Equal(http.StatusOK, status, team)
	r.Equal("admin", team["role"])
	env.requireRole("alice@acme.com", models.MemberRoleAdmin)
	env.requireRole("bob@acme.com", models.MemberRoleUser)

	status, _ = env.call(http.MethodPatch, "/teams/"+id, env.ownerToken, `{"role":"owner"}`)
	r.Equal(http.StatusUnprocessableEntity, status)
	status, _ = env.call(http.MethodPatch, "/teams/platform", env.ownerToken, `{"role":"admin"}`)
	r.Equal(http.StatusUnprocessableEntity, status, "a team made by hand gives no role")

	// Entra adds and removes with a filter or a list of values.
	env.mustSCIM(http.StatusNoContent, http.MethodPatch, "/Groups/"+id,
		`{"Operations":[{"op":"Add","path":"members","value":[{"value":"`+bob+`"}]}]}`)
	env.requireRole("bob@acme.com", models.MemberRoleAdmin)

	env.mustSCIM(http.StatusNoContent, http.MethodPatch, "/Groups/"+id,
		`{"Operations":[{"op":"remove","path":"members[value eq \"`+alice+`\"]"}]}`)
	env.requireRole("alice@acme.com", models.MemberRoleUser)

	env.mustSCIM(http.StatusBadRequest, http.MethodPatch, "/Groups/"+id,
		`{"Operations":[{"op":"add","path":"members","value":[{"value":"nobody"}]}]}`)

	// Bob leaves the group, and the application with it. Okta sends active: false
	// and the unchanged name of the group, never the removal: coming back without
	// the group must not give its role back.
	rename := `{"Operations":[{"op":"replace","value":{"id":"` + id + `","displayName":"Platform"}}]}`
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+bob, oktaDeactivate)
	env.mustSCIM(http.StatusNoContent, http.MethodPatch, "/Groups/"+id, rename)
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+bob, activate)
	env.requireRole("bob@acme.com", models.MemberRoleUser)

	// Coming back to the group gives the role back: Okta adds the member again.
	env.mustSCIM(http.StatusNoContent, http.MethodPatch, "/Groups/"+id,
		`{"Operations":[{"op":"add","path":"members","value":[{"value":"`+bob+`","display":"bob@acme.com"}]}]}`)
	env.requireRole("bob@acme.com", models.MemberRoleAdmin)

	// A member added while inactive has the role once back, unless the group let
	// them go meanwhile.
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+bob, oktaDeactivate)
	env.mustSCIM(http.StatusNoContent, http.MethodPatch, "/Groups/"+id,
		`{"Operations":[{"op":"add","path":"members","value":[{"value":"`+bob+`"}]}]}`)
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+bob, activate)
	env.requireRole("bob@acme.com", models.MemberRoleAdmin)

	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+bob, oktaDeactivate)
	env.mustSCIM(http.StatusNoContent, http.MethodPatch, "/Groups/"+id,
		`{"Operations":[{"op":"add","path":"members","value":[{"value":"`+bob+`"}]}]}`)
	env.mustSCIM(http.StatusOK, http.MethodPut, "/Groups/"+id,
		`{"displayName":"Platform team","members":[{"value":"`+alice+`"}]}`)
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+bob, activate)
	env.requireRole("bob@acme.com", models.MemberRoleUser)
	env.requireRole("alice@acme.com", models.MemberRoleAdmin)

	// SolidPing does not change what the identity provider manages.
	for _, attempt := range [][3]string{
		{http.MethodPatch, "/teams/" + id, `{"name":"Mine"}`},
		{http.MethodDelete, "/teams/" + id, ``},
		{http.MethodPut, "/teams/" + id + "/members/" + env.viewerUser.UID, ``},
		{http.MethodDelete, "/teams/" + id + "/members/" + env.viewerUser.UID, ``},
	} {
		attemptStatus, out := env.call(attempt[0], attempt[1], env.ownerToken, attempt[2])
		r.Equal(http.StatusConflict, attemptStatus, attempt)
		r.Equal("TEAM_MANAGED_BY_SCIM", out["code"])
	}

	env.mustSCIM(http.StatusNoContent, http.MethodDelete, "/Groups/"+id, ``)
	env.requireRole("alice@acme.com", models.MemberRoleUser)

	status, _ = env.call(http.MethodGet, "/teams/platform", env.ownerToken, ``)
	r.Equal(http.StatusOK, status)
}

// TestSCIMRolesLeaveHandGivenOnesAlone: a team raises a role given by hand, and
// never lowers it.
func TestSCIMRolesLeaveHandGivenOnesAlone(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)

	env.newMember("admin@acme.com", models.MemberRoleAdmin)
	admin, owner := env.provision("admin@acme.com"), env.provision("owner@acme.com")

	group := env.mustSCIM(http.StatusCreated, http.MethodPost, "/Groups",
		`{"displayName":"Readers","members":[{"value":"`+admin+`"},{"value":"`+owner+`"}]}`)
	id, _ := group["id"].(string)

	status, out := env.call(http.MethodPatch, "/teams/"+id, env.ownerToken, `{"role":"viewer"}`)
	r.Equal(http.StatusOK, status, out)
	env.requireRole("admin@acme.com", models.MemberRoleAdmin)
	env.requireRole("owner@acme.com", models.MemberRoleOwner)
}

// TestSCIMConnection: who can connect an identity provider, and what a token opens.
func TestSCIMConnection(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)
	ctx := context.Background()

	admin := env.adminToken()
	for _, token := range []string{admin, env.userToken, env.viewerToken} {
		status, _ := env.call(http.MethodPost, "/scim/tokens", token, `{"name":"Mine"}`)
		r.Equal(http.StatusForbidden, status, "owners only")
	}

	orgUID := env.org.UID
	r.NoError(env.server.dbService.CreateUserToken(ctx,
		models.NewUserToken(env.owner.UID, &orgUID, "pat_owner", models.TokenTypePAT)))
	status, _ := env.call(http.MethodPost, "/scim/tokens", "pat_owner", `{"name":"Mine"}`)
	r.Equal(http.StatusForbidden, status, "an API token cannot create a stronger one")

	alice := env.provision("alice@acme.com")
	bob := env.provision("bob@acme.com")
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+bob, oktaDeactivate)
	group := env.mustSCIM(http.StatusCreated, http.MethodPost, "/Groups",
		`{"displayName":"Ops","members":[{"value":"`+alice+`"}]}`)
	id, _ := group["id"].(string)

	status, out := env.call(http.MethodGet, "/scim", env.ownerToken, ``)
	r.Equal(http.StatusOK, status)
	r.Equal(true, out["enabled"])
	r.EqualValues(1, out["users"])
	r.EqualValues(1, out["groups"])
	tokens, _ := out["tokens"].([]any)
	r.Len(tokens, 1)
	token, _ := tokens[0].(map[string]any)
	r.Equal("Okta", token["name"])
	r.NotEmpty(token["lastUsedAt"])
	r.NotContains(token, "token", "its value is shown once")

	// The SCIM token opens nothing else, and only its own organization.
	status, _ = env.call(http.MethodGet, "/checks", env.token, ``)
	r.Equal(http.StatusUnauthorized, status)

	other := models.NewOrganization("scim-other", "Other")
	r.NoError(env.server.dbService.CreateOrganization(ctx, other))
	mine := env.org
	env.org = other
	env.mustSCIM(http.StatusUnauthorized, http.MethodGet, "/Users", ``)
	env.org = mine

	// Disconnecting keeps everybody, and gives the management back.
	status, _ = env.call(http.MethodDelete, "/scim", env.ownerToken, ``)
	r.Equal(http.StatusNoContent, status)
	env.mustSCIM(http.StatusUnauthorized, http.MethodGet, "/Users", ``)
	env.requireRole("alice@acme.com", models.MemberRoleUser)

	status, out = env.call(http.MethodPatch, "/teams/"+id, env.ownerToken, `{"name":"Operations"}`)
	r.Equal(http.StatusOK, status, out)
	r.Equal(false, out["managedByScim"])

	status, out = env.call(http.MethodPost, "/members", env.ownerToken, `{"email":"bob@acme.com","role":"user"}`)
	r.Equal(http.StatusCreated, status, out)

	status, _ = env.call(http.MethodDelete, "/scim", env.ownerToken, ``)
	r.Equal(http.StatusNotFound, status)

	// Connecting again starts from nothing: the old token stays dead.
	previous := env.token
	env.token, _ = env.newToken(`{"name":"Entra"}`)
	env.mustSCIM(http.StatusOK, http.MethodGet, "/Users", ``)
	env.token = previous
	env.mustSCIM(http.StatusUnauthorized, http.MethodGet, "/Users", ``)
}

// TestSCIMTokens: a token is replaced without a cut, expires, and is revoked
// alone.
func TestSCIMTokens(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)
	ctx := context.Background()

	first := env.token
	works := func(token string) bool {
		env.token = token
		status, _ := env.scim(http.MethodGet, "/Users", ``)

		return status == http.StatusOK
	}

	for _, body := range []string{
		``, `{}`, `{"name":"  "}`, `{"name":"` + strings.Repeat("a", 101) + `"}`,
		`{"name":"Okta","expiresAt":"2020-01-01T00:00:00Z"}`, `{"name":"Okta","expiresAt":"tomorrow"}`,
	} {
		status, out := env.call(http.MethodPost, "/scim/tokens", env.ownerToken, body)
		r.Equal(http.StatusBadRequest, status, body)
		r.Equal("VALIDATION_ERROR", out["code"], body)
	}

	in30Days := time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	second, secondUID := env.newToken(`{"name":" Okta 2027 ","expiresAt":"` + in30Days + `"}`)
	r.True(works(first), "the previous token works until it is revoked")
	r.True(works(second))

	status, out := env.call(http.MethodGet, "/scim", env.ownerToken, ``)
	r.Equal(http.StatusOK, status)

	tokens, _ := out["tokens"].([]any)
	r.Len(tokens, 2)
	newest, _ := tokens[0].(map[string]any)
	oldest, _ := tokens[1].(map[string]any)
	r.Equal("Okta 2027", newest["name"])
	r.Equal(in30Days, newest["expiresAt"])
	r.NotContains(oldest, "expiresAt")

	// Revoking one leaves the other alone.
	firstUID, _ := oldest["uid"].(string)
	revoke := func(uid, token string) int {
		revokeStatus, _ := env.call(http.MethodDelete, "/scim/tokens/"+uid, token, ``)

		return revokeStatus
	}

	r.Equal(http.StatusForbidden, revoke(firstUID, env.adminToken()), "owners only")
	r.True(works(first))
	r.Equal(http.StatusNoContent, revoke(firstUID, env.ownerToken))
	r.False(works(first))
	r.True(works(second))
	r.Equal(http.StatusNotFound, revoke(firstUID, env.ownerToken))

	// Another token of the organization is not one of the identity provider.
	pat := models.NewUserToken(env.owner.UID, &env.org.UID, "pat_owner", models.TokenTypePAT)
	r.NoError(env.server.dbService.CreateUserToken(ctx, pat))
	r.Equal(http.StatusNotFound, revoke(pat.UID, env.ownerToken))

	// An expired token is refused, and still listed: it says why.
	past := time.Now().Add(-time.Minute)
	_, err := env.server.dbService.DB().NewUpdate().Model((*models.UserToken)(nil)).
		Set("expires_at = ?", past).Where("uid = ?", secondUID).Exec(ctx)
	r.NoError(err)
	r.False(works(second))

	_, out = env.call(http.MethodGet, "/scim", env.ownerToken, ``)
	r.Len(out["tokens"], 1)

	// Without any token left, the teams are still the identity provider's.
	r.Equal(http.StatusNoContent, revoke(secondUID, env.ownerToken))
	_, out = env.call(http.MethodGet, "/scim", env.ownerToken, ``)
	r.Equal(true, out["enabled"])
	r.Equal([]any{}, out["tokens"])

	created := env.audit(models.EventTypeOrgSCIMTokenCreated)
	r.Len(created, 2)
	r.Equal("Okta 2027", created[0].Payload["target_name"])
	r.Equal("user", created[0].ActorType)
	r.Equal(second[:len("scim_")+8], created[0].Payload["token_prefix"])

	revoked := env.audit(models.EventTypeOrgSCIMTokenRevoked)
	r.Len(revoked, 2)
	r.Equal("Okta", revoked[1].Payload["target_name"])
}

// TestSCIMAuditLog: the changes of the identity provider carry its name, and a
// team event says who came in or left.
func TestSCIMAuditLog(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)

	const provider = "Identity provider (SCIM)"

	created := env.mustSCIM(http.StatusCreated, http.MethodPost, "/Users", scimAliceBody)
	alice, _ := created["id"].(string)
	env.mustSCIM(http.StatusCreated, http.MethodPost, "/Groups",
		`{"displayName":"Ops","members":[{"value":"`+alice+`"}]}`)

	// A team made by hand, where an admin put Alice.
	handMade := env.mustCreate("/teams", env.ownerToken, `{"name":"Platform"}`)
	member := env.member("alice@acme.com")
	status, out := env.call(http.MethodPut, "/teams/"+handMade+"/members/"+member.UserUID, env.ownerToken, ``)
	r.Less(status, http.StatusMultipleChoices, out)

	added := env.audit(models.EventTypeTeamMembersChanged)
	r.Len(added, 2)
	r.Equal("user", added[0].ActorType, "the owner")
	r.Equal("service", added[1].ActorType)
	r.Equal(provider, added[1].ActorName)

	for _, row := range added {
		r.Equal("added", row.Payload["action"])
		r.Equal("alice@acme.com", row.Payload["email"])
		r.Equal("Alice Martin", row.TargetUserName)
	}

	// Deactivated, she leaves both teams, and the log says so.
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+alice, oktaDeactivate)

	rows := env.audit(models.EventTypeTeamMembersChanged)
	r.Len(rows, 4)

	left := make([]string, 0, 2)

	for _, row := range rows[:2] {
		r.Equal("removed", row.Payload["action"])
		r.Equal("alice@acme.com", row.Payload["email"])
		r.Equal(provider, row.ActorName)

		name, _ := row.Payload["target_name"].(string)
		left = append(left, name)
	}

	r.ElementsMatch([]string{"Ops", "Platform"}, left)

	joined := env.audit(models.EventTypeMemberJoined)
	r.NotEmpty(joined)
	r.Equal(provider, joined[0].ActorName)
	r.Equal("service", joined[0].ActorType)

	// The name stays in the log once the identity provider is disconnected.
	status, _ = env.call(http.MethodDelete, "/scim", env.ownerToken, ``)
	r.Equal(http.StatusNoContent, status)
	r.Equal(provider, env.audit(models.EventTypeTeamMembersChanged)[0].ActorName)
}

// TestSCIMAccountIsNotAPerson: the service account of the identity provider is
// in no list, takes no seat, and nobody can page it, invite it or sign it in.
func TestSCIMAccountIsNotAPerson(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)
	ctx := context.Background()

	account, err := env.server.dbService.GetSCIMAccount(ctx, env.org.UID)
	r.NoError(err)

	members, err := env.server.dbService.ListMembersByOrg(ctx, env.org.UID)
	r.NoError(err)

	for _, member := range members {
		r.NotEqual(account.UID, member.UserUID)
	}

	status, out := env.call(http.MethodPost, "/members", env.ownerToken,
		`{"email":"`+account.Email+`","role":"admin"}`)
	r.Equal(http.StatusNotFound, status, out)

	// Nobody pages it. The owner is the positive control.
	policy := func(userUID string) (int, map[string]any) {
		return env.call(http.MethodPost, "/escalation-policies", env.ownerToken, `{"name":"Night","steps":[`+
			`{"targets":[{"type":"all_admins"},{"type":"user","targetUid":"`+userUID+`"}]}]}`)
	}
	schedule := func(userUID string) (int, map[string]any) {
		return env.call(http.MethodPost, "/on-call-schedules", env.ownerToken, `{"name":"Primary",`+
			`"timezone":"UTC","rotationType":"daily","handoffTime":"09:00","startAt":"2026-12-01T00:00:00Z",`+
			`"userUids":["`+userUID+`"]}`)
	}

	for _, create := range []func(string) (int, map[string]any){policy, schedule} {
		status, out = create(account.UID)
		r.Equal(http.StatusBadRequest, status, out)
		status, out = create(env.owner.UID)
		r.Equal(http.StatusCreated, status, out)
	}

	// Its token opens no session, and a session forged for it opens nothing.
	forged := mintTestToken(t, env.server, account.UID, env.org.Slug, string(models.MemberRoleOwner), false)
	for _, path := range []string{"/checks", "/scim", "/members"} {
		status, _ = env.call(http.MethodGet, path, forged, ``)
		r.GreaterOrEqual(status, http.StatusUnauthorized, path)
		status, _ = env.call(http.MethodGet, path, env.token, ``)
		r.Equal(http.StatusUnauthorized, status, path)
	}
}

// TestSCIMRefusesSessions: the protocol is not another door for the members.
func TestSCIMRefusesSessions(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)

	for _, token := range []string{env.ownerToken, env.viewerToken, "scim_wrong", ""} {
		status, out := env.call(http.MethodGet, "/scim/v2/Users", token, ``)
		require.Equal(t, http.StatusUnauthorized, status)
		require.Equal(t, "401", out["status"])
	}
}

// TestSCIMAfterARename: the identity provider keeps the address it was given.
func TestSCIMAfterARename(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)

	status, out := env.call(http.MethodPatch, "", env.ownerToken, `{"slug":"renamed-org"}`)
	require.Equal(t, http.StatusOK, status, out)

	env.provision("alice@acme.com")
	env.requireRole("alice@acme.com", models.MemberRoleUser)
}

// TestSCIMIsSelfHostedOnly: the hosted service refuses the connection.
func TestSCIMIsSelfHostedOnly(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	env.server.config.Deployment.Mode = config.DeploymentModeSaaS

	status, out := env.call(http.MethodPost, "/scim/tokens", env.ownerToken, `{"name":"Okta"}`)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, "SCIM_UNAVAILABLE", out["code"])

	status, out = env.call(http.MethodGet, "/scim", env.ownerToken, ``)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, false, out["available"])

	env.mustSCIM(http.StatusUnauthorized, http.MethodGet, "/Users", ``)
}

func TestSCIMDiscoveryAndErrors(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)

	out := env.mustSCIM(http.StatusOK, http.MethodGet, "/ServiceProviderConfig", ``)
	r.Equal(map[string]any{"supported": true}, out["patch"])

	r.EqualValues(2, env.mustSCIM(http.StatusOK, http.MethodGet, "/ResourceTypes", ``)["totalResults"])
	r.EqualValues(2, env.mustSCIM(http.StatusOK, http.MethodGet, "/Schemas", ``)["totalResults"])
	env.mustSCIM(http.StatusOK, http.MethodGet, "/Schemas/urn:ietf:params:scim:schemas:core:2.0:User", ``)
	env.mustSCIM(http.StatusNotFound, http.MethodGet, "/ResourceTypes/Device", ``)

	r.Equal("invalidFilter",
		env.mustSCIM(http.StatusBadRequest, http.MethodGet, filterPath("/Users", `userName sw "a"`), ``)["scimType"])
	r.Equal("invalidSyntax", env.mustSCIM(http.StatusBadRequest, http.MethodPost, "/Users", `{`)["scimType"])

	env.provision("alice@acme.com")
	env.provision("bob@acme.com")
	second := env.mustSCIM(http.StatusOK, http.MethodGet, "/Users?startIndex=2&count=1", ``)
	r.EqualValues(2, second["totalResults"])
	r.EqualValues(1, second["itemsPerPage"])
	r.EqualValues(2, second["startIndex"])
	r.Equal([]any{}, env.mustSCIM(http.StatusOK, http.MethodGet, "/Users?count=0", ``)["Resources"])
}

// scimEmails returns the recipients and the bodies of the queued notices.
func (e *scimEnv) scimEmails() map[string]string {
	e.t.Helper()

	jobs, err := e.server.dbService.ListJobs(context.Background(), &e.org.UID, 100)
	require.NoError(e.t, err)

	notices := map[string]string{}

	for _, job := range jobs {
		content, marshalErr := json.Marshal(job.Config)
		require.NoError(e.t, marshalErr)

		if !strings.Contains(string(content), email.TemplateSCIMMemberRemoved) {
			continue
		}

		for _, address := range []string{"owner@acme.com", "admin@acme.com", "user@acme.com"} {
			if strings.Contains(string(content), `"`+address+`"`) {
				notices[address] = string(content)
			}
		}
	}

	return notices
}

// TestSCIMTellsWhoIsStillOnCall: removing somebody an on-call schedule counts
// on tells the admins, and only them.
func TestSCIMTellsWhoIsStillOnCall(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)
	ctx := t.Context()

	env.newMember("admin@acme.com", models.MemberRoleAdmin)
	env.newMember("user@acme.com", models.MemberRoleUser)
	quiet := env.provision("bob@acme.com")
	id := env.provision("alice@acme.com")

	schedule := models.NewOnCallSchedule(env.org.UID, "Night shift", "UTC", models.RotationTypeWeekly)
	r.NoError(env.server.dbService.CreateOnCallSchedule(ctx, schedule))
	r.NoError(env.server.dbService.ReplaceOnCallScheduleUsers(
		ctx, schedule.UID, []string{env.member("alice@acme.com").UserUID}))

	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+quiet, oktaDeactivate)
	r.Empty(env.scimEmails(), "nobody counts on this person")

	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, oktaDeactivate)

	notices := env.scimEmails()
	r.Len(notices, 2)
	r.Contains(notices["owner@acme.com"], "Night shift")
	r.Contains(notices["admin@acme.com"], "Night shift")
}

// TestSCIMRemovedPersonCannotSignBackIn: no rule of the organization gives back
// the access its identity provider took away.
func TestSCIMRemovedPersonCannotSignBackIn(t *testing.T) {
	t.Parallel()

	env := newSCIMEnv(t)
	r := require.New(t)
	ctx := t.Context()

	id := env.provision("alice@acme.com")
	user, err := env.server.dbService.GetUserByEmail(ctx, "alice@acme.com")
	r.NoError(err)
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, oktaDeactivate)
	r.NoError(env.server.dbService.SetOrgParameter(
		ctx, env.org.UID, "registration.email_pattern", `.*@acme\.com`, false))

	member, pending, err := env.server.authService.JoinOrgViaLogin(ctx, env.org, user)
	r.NoError(err)
	r.Nil(member)
	r.True(pending)

	// Control: the same rule admits somebody the identity provider never removed.
	now := time.Now()
	other := models.NewUser("carol@acme.com")
	other.EmailVerifiedAt = &now
	r.NoError(env.server.dbService.CreateUser(ctx, other))

	member, _, err = env.server.authService.JoinOrgViaLogin(ctx, env.org, other)
	r.NoError(err)
	r.NotNil(member)
}

// scimReturn is an organization that lets in anybody at acme.com, and whose
// identity provider removed alice@acme.com.
type scimReturn struct {
	*scimEnv
	aliceID string
	alice   *models.User
}

func newSCIMReturn(t *testing.T) *scimReturn {
	t.Helper()

	env := newSCIMEnv(t)
	id := env.provision("Alice@acme.com")

	alice, err := env.server.dbService.GetUserByEmail(t.Context(), "alice@acme.com")
	require.NoError(t, err)
	require.NoError(t, env.server.dbService.SetOrgParameter(
		t.Context(), env.org.UID, "registration.email_pattern", `(?i)^.*@acme\.com$`, false))

	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+id, oktaDeactivate)

	return &scimReturn{scimEnv: env, aliceID: id, alice: alice}
}

func (e *scimReturn) deleteAliceAccount() {
	e.t.Helper()

	require.NoError(e.t, e.server.authService.DeleteAccount(
		e.t.Context(), e.alice.UID, auth.DeleteAccountRequest{Email: e.alice.Email}))
}

// newAccount creates a verified account without going through a sign-up.
func (e *scimReturn) newAccount(email string) *models.User {
	e.t.Helper()

	user := models.NewUser(email)
	now := time.Now()
	user.EmailVerifiedAt = &now
	require.NoError(e.t, e.server.dbService.CreateUser(e.t.Context(), user))

	return user
}

// callAuth sends a request to /api/v1/auth, signed in when the user is not nil.
func (e *scimReturn) callAuth(path string, user *models.User, body string) (int, map[string]any) {
	e.t.Helper()

	req, err := http.NewRequestWithContext(
		e.t.Context(), http.MethodPost, e.ts.URL+"/api/v1/auth"+path, strings.NewReader(body))
	require.NoError(e.t, err)
	req.Header.Set("Content-Type", "application/json")

	if user != nil {
		req.Header.Set("Authorization", "Bearer "+mintTestToken(e.t, e.server, user.UID, "", "", false))
	}

	resp, err := e.ts.Client().Do(req)
	require.NoError(e.t, err)

	defer func() { _ = resp.Body.Close() }()

	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)

	return resp.StatusCode, out
}

// TestSCIMRemovedPersonSignsUpAgain: a new account at the address of a removed
// person joins nothing on its own (spec 2026-12-31-04).
//
//nolint:paralleltest // signUp installs the process-wide operator notice dispatcher
func TestSCIMRemovedPersonSignsUpAgain(t *testing.T) {
	cases := []struct {
		name, email   string
		deleteAccount bool
		joins         bool
	}{
		{name: "same address, after deleting the account", email: "alice@acme.com", deleteAccount: true},
		{name: "other case, after deleting the account", email: "ALICE@Acme.com", deleteAccount: true},
		{name: "tagged address", email: "alice+again@acme.com"},
		{name: "tagged address, after deleting the account", email: "Alice+again@acme.com", deleteAccount: true},
		{name: "somebody else", email: "carol@acme.com", joins: true},
		{name: "a dot makes somebody else", email: "al.ice@acme.com", joins: true},
	}

	for i := range cases {
		testCase := &cases[i]

		t.Run(testCase.name, func(t *testing.T) {
			r := require.New(t)
			env := newSCIMReturn(t)

			if testCase.deleteAccount {
				env.deleteAliceAccount()
			}

			// The same rule in an organization that has no identity provider.
			free := models.NewOrganization("free-org", "Free")
			r.NoError(env.server.dbService.CreateOrganization(t.Context(), free))
			r.NoError(env.server.dbService.SetOrgParameter(
				t.Context(), free.UID, "registration.email_pattern", `(?i)^.*@acme\.com$`, false))

			env.server.config.Auth.RegistrationEmailPattern = ".*"
			user := signUp(t.Context(), t, env.server, testCase.email)
			r.NotEqual(env.alice.UID, user.UID)

			_, err := env.server.dbService.GetMemberByUserAndOrg(t.Context(), user.UID, free.UID)
			r.NoError(err, "no identity provider removed them there")

			if testCase.joins {
				r.NotNil(env.member(user.Email))

				return
			}

			r.Nil(env.member(user.Email))

			member, pending, err := env.server.authService.JoinOrgViaLogin(t.Context(), env.org, user)
			r.NoError(err)
			r.Nil(member)
			r.True(pending)
		})
	}
}

// TestSCIMRemovedPersonNewAccountIsRefused: nobody lets the new account in
// without the identity provider, and the identity provider can.
func TestSCIMRemovedPersonNewAccountIsRefused(t *testing.T) {
	t.Parallel()

	env := newSCIMReturn(t)
	r := require.New(t)

	const code = "MEMBER_DEPROVISIONED"

	invite := func(address string) string {
		status, out := env.call(http.MethodPost, "/invitations", env.ownerToken,
			`{"email":"`+address+`","role":"user","expiresIn":"24h"}`)
		r.Equal(http.StatusCreated, status, out)

		token, _ := out["token"].(string)
		r.NotEmpty(token)

		return token
	}
	accept := func(address string, user *models.User) {
		status, out := env.callAuth("/accept-invite", user,
			`{"token":"`+invite(address)+`","name":"Alice","password":"supersecret123"}`)
		r.Equal(http.StatusConflict, status, out)
		r.Equal(code, out["code"])
	}

	env.deleteAliceAccount()

	// No account yet: the invited address tells who it is, and none is created.
	accept("alice+new@acme.com", nil)
	_, err := env.server.dbService.GetUserByEmail(t.Context(), "alice+new@acme.com")
	r.ErrorIs(err, sql.ErrNoRows)

	again := env.newAccount("alice@acme.com")
	accept("alice@acme.com", again)

	status, out := env.callAuth("/membership-requests", again, `{"orgSlug":"`+env.org.Slug+`"}`)
	r.Equal(http.StatusConflict, status, out)
	r.Equal(code, out["code"])

	request := models.NewMembershipRequest(env.org.UID, again.UID, nil)
	r.NoError(env.server.dbService.CreateMembershipRequest(t.Context(), request))
	status, out = env.call(http.MethodPost, "/membership-requests/"+request.UID+"/approve", env.ownerToken, `{}`)
	r.Equal(http.StatusConflict, status, out)
	r.Equal(code, out["code"])

	status, out = env.call(http.MethodPost, "/members", env.ownerToken, `{"email":"alice@acme.com","role":"user"}`)
	r.Equal(http.StatusConflict, status, out)
	r.Equal(code, out["code"])
	r.Nil(env.member("alice@acme.com"))

	// The identity provider gives the access back: the new account is a member,
	// and the address is no longer refused.
	env.mustSCIM(http.StatusOK, http.MethodPatch, "/Users/"+env.aliceID, activate)
	env.requireRole("alice@acme.com", models.MemberRoleUser)

	other := env.newAccount("alice+phone@acme.com")
	member, _, err := env.server.authService.JoinOrgViaLogin(t.Context(), env.org, other)
	r.NoError(err)
	r.NotNil(member)
}

// TestSCIMPersonCreatedAgainWithAnotherAccount: deleted then created again at the
// identity provider, a person has two records, and the active one decides.
func TestSCIMPersonCreatedAgainWithAnotherAccount(t *testing.T) {
	t.Parallel()

	env := newSCIMReturn(t)
	r := require.New(t)

	env.mustSCIM(http.StatusNoContent, http.MethodDelete, "/Users/"+env.aliceID, ``)
	env.deleteAliceAccount()

	again := env.newAccount("alice+again@acme.com")
	member, _, err := env.server.authService.JoinOrgViaLogin(t.Context(), env.org, again)
	r.NoError(err)
	r.Nil(member)

	r.NotEqual(env.aliceID, env.provision("alice@acme.com"))
	env.requireRole("alice@acme.com", models.MemberRoleUser)

	member, _, err = env.server.authService.JoinOrgViaLogin(t.Context(), env.org, again)
	r.NoError(err)
	r.NotNil(member)
}

// TestApproveRequestOfADeletedAccount: an account deleted since it asked gets no
// membership.
func TestApproveRequestOfADeletedAccount(t *testing.T) {
	t.Parallel()

	env := newSCIMReturn(t)
	r := require.New(t)

	carol := env.newAccount("carol@acme.com")
	request := models.NewMembershipRequest(env.org.UID, carol.UID, nil)
	r.NoError(env.server.dbService.CreateMembershipRequest(t.Context(), request))
	r.NoError(env.server.authService.DeleteAccount(
		t.Context(), carol.UID, auth.DeleteAccountRequest{Email: carol.Email}))

	status, out := env.call(http.MethodPost, "/membership-requests/"+request.UID+"/approve", env.ownerToken, `{}`)
	r.Equal(http.StatusNotFound, status, out)
}
