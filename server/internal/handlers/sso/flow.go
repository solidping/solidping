package sso

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/oauthstate"
)

const (
	flowPrefix = "sso_state:"
	flowTTL    = 10 * time.Minute
	testPrefix = "sso_test:"
	testTTL    = 15 * time.Minute

	stateKeyValue = "value"
)

// ErrUnknownFlow means that the callback does not answer a request of ours, or
// answers it too late.
var ErrUnknownFlow = errors.New("this sign-in was not started here, or it took too long")

// ErrTestNotFound means that there is no such test, or that it is too old.
var ErrTestNotFound = errors.New("test not found")

// flow is a sign-in under way at the provider.
type flow struct {
	ConnectionUID string `json:"connectionUid"`
	OrgSlug       string `json:"orgSlug"`
	ReturnTo      string `json:"returnTo"`
	Nonce         string `json:"nonce"`
	Verifier      string `json:"verifier"`
	// BindingHash ties it to the browser that started it: the state alone says
	// nothing about who opens the callback.
	BindingHash string `json:"bindingHash"`
	// TestUID is set for a test, Draft when it is the draft that is tested, and
	// Fingerprint then says which draft.
	TestUID     string `json:"testUid,omitempty"`
	Draft       bool   `json:"draft,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

func (s *Service) putState(ctx context.Context, key string, value any, ttl time.Duration) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode the state: %w", err)
	}

	return s.DB.SetStateEntry(ctx, nil, key, &models.JSONMap{stateKeyValue: string(raw)}, &ttl)
}

func (s *Service) getState(ctx context.Context, key string, value any) bool {
	entry, err := s.DB.GetStateEntry(ctx, nil, key)
	if err != nil || entry == nil || entry.Value == nil {
		return false
	}

	raw, _ := (*entry.Value)[stateKeyValue].(string)

	return raw != "" && json.Unmarshal([]byte(raw), value) == nil
}

// Departure is a browser on its way to the provider.
type Departure struct {
	// URL is the address to open, and binding what the browser has to keep.
	URL     string
	binding *oauthstate.SignInBinding
}

// begin sends somebody to the provider.
func (s *Service) begin(
	ctx context.Context, provider *idp.Provider, started *flow, loginHint string,
) (*Departure, error) {
	request := idp.NewFlow()
	started.Nonce, started.Verifier = request.Nonce, request.Verifier

	target, err := s.client(started.OrgSlug == serverScope).AuthorizeURL(ctx, provider, request, loginHint)
	if err != nil {
		return nil, err
	}

	binding, bindingHash, err := oauthstate.NewSignInBinding(request.State, provider.RedirectURL)
	if err != nil {
		return nil, err
	}

	started.BindingHash = bindingHash

	if err = s.putState(ctx, flowPrefix+request.State, started, flowTTL); err != nil {
		return nil, fmt.Errorf("keep the state: %w", err)
	}

	return &Departure{URL: target, binding: binding}, nil
}

// finishFlow returns the request a callback answers. It only does so once, and
// for the browser that started it: binding is what this one holds. Another
// browser does not use the state up.
func (s *Service) finishFlow(ctx context.Context, connectionUID, state, binding string) (*flow, error) {
	var started flow
	if state == "" || !s.getState(ctx, flowPrefix+state, &started) || started.ConnectionUID != connectionUID {
		return nil, ErrUnknownFlow
	}

	if !oauthstate.BindingMatches(started.BindingHash, binding) {
		return nil, ErrUnknownFlow
	}

	if live, err := s.DB.DeleteStateEntry(ctx, nil, flowPrefix+state); err != nil || !live {
		return nil, ErrUnknownFlow
	}

	return &started, nil
}

// errCanceled is somebody who changed their mind at the provider.
var errCanceled = errors.New("the sign-in was canceled")

// finishAtProvider reads what the provider answered to a request.
func (s *Service) finishAtProvider(
	ctx context.Context, connection *models.SSOConnection, started *flow, query url.Values,
) (*idp.Person, error) {
	if idp.Canceled(query) && started.TestUID == "" {
		return nil, errCanceled
	}

	if failure := idp.CallbackError(query); failure != nil {
		return nil, failure
	}

	provider, err := s.provider(ctx, connection, started.Draft)
	if err != nil {
		return nil, err
	}

	if started.Draft && fingerprint(connection) != started.Fingerprint {
		return nil, &idp.Error{Reason: ReasonSettingsChanged}
	}

	return s.client(connection.OrgUID() == "").Finish(ctx, provider,
		&idp.Flow{State: query.Get("state"), Nonce: started.Nonce, Verifier: started.Verifier}, query.Get("code"))
}

// TestStatus is how far a test went.
type TestStatus string

const (
	// TestPending is a test still at the provider.
	TestPending TestStatus = "pending"
	// TestPassed is a test after which the settings can be used.
	TestPassed TestStatus = "passed"
	// TestFailed is any other one.
	TestFailed TestStatus = "failed"
)

// TestResponse is what a test sign-in found. A test never creates, links nor
// signs in anybody.
type TestResponse struct {
	UID    string     `json:"uid"`
	Status TestStatus `json:"status"`
	// Draft is false for a test of the settings in use.
	Draft bool `json:"draft"`
	// Reason says why the person would be refused. A test can pass all the same:
	// the settings work, and this account is the problem.
	Reason idp.Reason `json:"reason,omitempty"`
	Detail string     `json:"detail,omitempty"`

	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
	// Account is what the sign-in would do: create, link, open, or confirm when
	// the holder of the account has to confirm the link.
	Account accountAction `json:"account,omitempty"`
	// Cleaned is true when the account would lose its earlier sign-in methods.
	Cleaned bool `json:"cleaned,omitempty"`
	// Membership is what it would do in the organization: member, joins or request.
	Membership membershipAction  `json:"membership,omitempty"`
	Role       models.MemberRole `json:"role,omitempty"`
	// Roles are what the groups of the person give, for the server only:
	// super_admin, org_admin.
	Roles []string `json:"roles,omitempty"`
	// Claims are the claims received.
	Claims map[string]any `json:"claims,omitempty"`
}

// StartTestResponse says where to sign in.
type StartTestResponse struct {
	UID string `json:"uid"`
	URL string `json:"url"`

	binding *oauthstate.SignInBinding
}

type storedTest struct {
	ConnectionUID string       `json:"connectionUid"`
	Response      TestResponse `json:"response"`
}

func settingsPage(orgSlug string) string {
	return config.DashboardBasePath + "/orgs/" + orgSlug + "/organization/identity-provider"
}

// StartTest starts a test sign-in with the draft, or with the settings in use
// when nothing is being prepared. returnTo is the page that shows the result,
// "" for the settings of the organization.
func (s *Service) StartTest(ctx context.Context, orgSlug, returnTo string) (*StartTestResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	connection, err := s.connection(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	if connection == nil {
		return nil, ErrNoConnection
	}

	draft := connection.DraftSettings != nil
	if !draft && s.liveSettings(connection) == nil {
		return nil, ErrNoDraft
	}

	if returnTo == "" {
		returnTo = settingsPage(org.Slug)
	}

	provider, err := s.provider(ctx, connection, draft)
	if err != nil {
		return nil, err
	}

	test := storedTest{
		ConnectionUID: connection.UID,
		Response:      TestResponse{UID: idp.NewFlow().State, Status: TestPending, Draft: draft},
	}
	started := &flow{
		ConnectionUID: connection.UID, OrgSlug: org.Slug, TestUID: test.Response.UID, Draft: draft,
		ReturnTo: returnTo + "?test=" + test.Response.UID,
	}

	if draft {
		started.Fingerprint = fingerprint(connection)
	}

	target, err := s.begin(ctx, provider, started, "")
	if err != nil {
		return nil, err
	}

	if err = s.putState(ctx, testPrefix+test.Response.UID, &test, testTTL); err != nil {
		return nil, fmt.Errorf("keep the test: %w", err)
	}

	return &StartTestResponse{UID: test.Response.UID, URL: target.URL, binding: target.binding}, nil
}

// GetTest returns what a test found.
func (s *Service) GetTest(ctx context.Context, orgSlug, uid string) (*TestResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	connection, err := s.connection(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	var test storedTest
	if connection == nil || !s.getState(ctx, testPrefix+uid, &test) || test.ConnectionUID != connection.UID {
		return nil, ErrTestNotFound
	}

	return &test.Response, nil
}

// finishTest keeps what a test found, and lets the draft be used when it passed.
func (s *Service) finishTest(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection, started *flow,
	person *idp.Person, failure error,
) {
	result := s.testResult(ctx, org, connection, started, person, failure)

	payload := models.JSONMap{"ok": result.Status == TestPassed}
	if result.Reason != "" {
		payload[auditKeyReason] = string(result.Reason)
	}

	s.audit(ctx, org.UID, models.EventTypeSSOConnectionTested, connection, payload)

	if result.Status == TestPassed && started.Draft {
		s.markTested(ctx, org, started.Fingerprint)
	}

	if err := s.putState(ctx, testPrefix+started.TestUID, &storedTest{
		ConnectionUID: connection.UID, Response: *result,
	}, testTTL); err != nil {
		slog.WarnContext(ctx, "Failed to keep the result of a test sign-in", "orgUID", org.UID, "error", err)
	}
}

func (s *Service) markTested(ctx context.Context, org *models.Organization, tested string) {
	_, err := s.change(ctx, org.Slug, func(_ *models.Organization, connection *models.SSOConnection) error {
		if connection.DraftSettings == nil || fingerprint(connection) != tested {
			return ErrNotTested
		}

		now := time.Now()
		connection.DraftTestedAt = &now

		return nil
	})
	if err != nil {
		slog.InfoContext(ctx, "A test sign-in does not count: the settings have changed since",
			"orgUID", org.UID, "error", err)
	}
}

func (s *Service) testResult(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection, started *flow,
	person *idp.Person, failure error,
) *TestResponse {
	result := &TestResponse{UID: started.TestUID, Status: TestFailed, Draft: started.Draft}

	if failure != nil {
		found := idp.AsError(failure)
		result.Reason, result.Detail = found.Reason, found.Detail

		return result
	}

	result.Email, result.Name, result.Claims = person.Email, person.Name, person.Claims

	settings := s.liveSettings(connection)
	if started.Draft {
		settings = connection.DraftSettings
	}

	decide := s.decide
	if isServer(org) {
		decide = s.decideForServer
	}

	decided, refused, err := decide(ctx, org, connection, settings, person)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to work out a test sign-in", "orgUID", org.UID, "error", err)
		result.Reason = idp.ReasonInternal

		return result
	}

	if refused != nil {
		result.Reason, result.Detail = refused.Reason, refused.Detail

		// The settings are right when only this account is refused.
		if refused.account {
			result.Status = TestPassed
		}

		return result
	}

	result.Status, result.Account, result.Cleaned = TestPassed, decided.action(), decided.unverified

	if isServer(org) {
		result.Roles = auth.GroupRoles(serverConfig(settings), person.Groups)

		return result
	}

	result.Membership, result.Role = s.membership(ctx, org, connection, decided.user)

	return result
}

type membershipAction string

const (
	membershipMember  membershipAction = "member"
	membershipJoins   membershipAction = "joins"
	membershipRequest membershipAction = "request"
)

// membership says what a sign-in would do in the organization.
func (s *Service) membership(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection, user *models.User,
) (membershipAction, models.MemberRole) {
	if user != nil {
		if member, err := s.DB.GetMemberByUserAndOrg(ctx, user.UID, org.UID); err == nil && member != nil {
			return membershipMember, member.Role
		}
	}

	if connection.JoinMode != models.SSOJoinAuto || s.Auth.CheckMembershipSlot(ctx, org.UID) != nil {
		return membershipRequest, ""
	}

	return membershipJoins, connection.JoinRole
}

// LookupRequest is the address somebody wants to sign in with.
type LookupRequest struct {
	Email string `json:"email"`
}

// LookupResponse says where the address signs in.
type LookupResponse struct {
	// Name is the connection's, LoginURL the path that starts the sign-in.
	Name     string `json:"name"`
	LoginURL string `json:"loginUrl"`
}

// Lookup finds the connection of the domain of an address. The answer depends
// on the domain only, never on whether the account exists.
func (s *Service) Lookup(ctx context.Context, address string) (*LookupResponse, error) {
	domain, err := s.DB.GetVerifiedOrgDomain(ctx, auth.MailDomain(address))
	if err != nil {
		return nil, ErrNoConnection
	}

	return s.signInOption(ctx, domain.OrganizationUID)
}

// SignInOption returns the connection to show on the sign-in page of an
// organization.
func (s *Service) SignInOption(ctx context.Context, orgSlug string) (auth.ProviderInfo, bool) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return auth.ProviderInfo{}, false
	}

	option, err := s.signInOption(ctx, org.UID)
	if err != nil {
		return auth.ProviderInfo{}, false
	}

	return auth.ProviderInfo{Name: option.Name, Type: providerTypeOrg, LoginURL: option.LoginURL}, true
}

// inUseTTL is how long the sign-in page can miss the first connection of the
// server, put in use on another instance.
const inUseTTL = time.Minute

type inUseAnswer struct {
	inUse bool
	at    time.Time
}

// InUse reports whether an organization of the server has a connection people
// can sign in with.
func (s *Service) InUse(ctx context.Context) bool {
	if known := s.inUse.Load(); known != nil && time.Since(known.at) < inUseTTL {
		return known.inUse
	}

	connections, err := s.DB.ListActiveSSOConnections(ctx)
	if err != nil {
		slog.WarnContext(ctx, "Failed to list the identity providers", "error", err)

		return false
	}

	answer := &inUseAnswer{at: time.Now()}
	for _, connection := range connections {
		answer.inUse = answer.inUse || connection.OrgUID() != ""
	}

	s.inUse.Store(answer)

	return answer.inUse
}

func (s *Service) signInOption(ctx context.Context, orgUID string) (*LookupResponse, error) {
	connection, err := s.connection(ctx, orgUID)
	if err != nil {
		return nil, err
	}

	if !connection.Active() {
		return nil, ErrNoConnection
	}

	return &LookupResponse{Name: connection.Name, LoginURL: auth.ConnectionLoginPath(connection.UID)}, nil
}

// signInTarget is the connection of a public route, with its organization.
func (s *Service) signInTarget(
	ctx context.Context, connectionUID string,
) (*models.SSOConnection, *models.Organization, error) {
	connection, err := s.DB.GetSSOConnectionByUID(ctx, connectionUID)
	if err != nil || connection.OrgUID() == "" {
		return nil, nil, ErrNoConnection
	}

	org, err := s.DB.GetOrganization(ctx, connection.OrgUID())
	if err != nil || org == nil {
		return nil, nil, ErrNoConnection
	}

	return connection, org, nil
}

// StartSignIn sends somebody to the provider of a connection. returnTo is where
// they want to land.
func (s *Service) StartSignIn(
	ctx context.Context, connection *models.SSOConnection, org *models.Organization, returnTo, loginHint string,
) (*Departure, error) {
	if !connection.Active() {
		return nil, ErrNoConnection
	}

	provider, err := s.provider(ctx, connection, false)
	if err != nil {
		return nil, err
	}

	return s.begin(ctx, provider, &flow{
		ConnectionUID: connection.UID, OrgSlug: org.Slug,
		ReturnTo: auth.PostLoginRedirect(ctx, returnTo, org.Slug),
	}, loginHint)
}
