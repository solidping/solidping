package idp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/httpclientpool"
)

const (
	// requestTimeout bounds each request to a provider.
	requestTimeout = 10 * time.Second
	// maxResponse bounds each of its answers.
	maxResponse = 1 << 20
	// issuerTTL is how long the endpoints of an issuer are remembered.
	issuerTTL = time.Hour

	claimEmail         = "email"
	claimName          = "name"
	claimPicture       = "picture"
	claimEmailVerified = "email_verified"
	claimHostedDomain  = "hd"
	// DefaultGroupsClaim is the claim read when the settings name none.
	DefaultGroupsClaim = "groups"

	maxDetailLen = 300
)

// Reason is the machine code of a refused sign-in or test.
type Reason string

// What can go wrong with the provider itself. The refusals that depend on the
// account are in internal/handlers/sso.
const (
	// ReasonIssuerUnreachable: no answer from the issuer.
	ReasonIssuerUnreachable Reason = "ISSUER_UNREACHABLE"
	// ReasonIssuerPrivate: the issuer is on an address this server does not call.
	ReasonIssuerPrivate Reason = "ISSUER_PRIVATE_ADDRESS"
	// ReasonIssuerInvalid: it answers, but not with a discovery document.
	ReasonIssuerInvalid Reason = "ISSUER_INVALID"
	// ReasonIssuerMismatch: the discovery document names another issuer.
	ReasonIssuerMismatch Reason = "ISSUER_MISMATCH"
	// ReasonSecretRefused: the provider refuses the client ID or its secret.
	ReasonSecretRefused Reason = "SECRET_REFUSED"
	// ReasonCodeRefused: the provider refuses the authorization code.
	ReasonCodeRefused Reason = "CODE_REFUSED"
	// ReasonTokenInvalid: the ID token is missing, or does not verify.
	ReasonTokenInvalid Reason = "TOKEN_INVALID"
	// ReasonProviderError: the provider sent the person back with an error.
	ReasonProviderError Reason = "PROVIDER_ERROR"
)

// Error is a failure of the provider. Detail is for whoever manages the
// connection: never a token nor a secret.
type Error struct {
	Reason Reason
	Detail string
	err    error
}

func (e *Error) Error() string {
	if e.err == nil {
		return string(e.Reason) + ": " + e.Detail
	}

	return string(e.Reason) + ": " + e.err.Error()
}

func (e *Error) Unwrap() error { return e.err }

// Provider is an OpenID Connect provider, ready to sign somebody in.
type Provider struct {
	Settings     *models.SSOSettings
	ClientSecret string
	RedirectURL  string
	// NeedsVerifiedEmail asks the userinfo endpoint when the ID token does not
	// say that the address is verified.
	NeedsVerifiedEmail bool
	// NeedsGroups asks it for the groups too: some providers only list them there.
	NeedsGroups bool
}

// Flow is what a sign-in keeps between its two halves.
type Flow struct {
	State string
	// Nonce ties the ID token to this request, and Verifier the code (PKCE).
	// Both are empty in a sign-in started by a version that had neither.
	Nonce, Verifier string
}

// EmailCheck is what the provider says of the address.
type EmailCheck int

const (
	// EmailUnsaid is a provider that sends no email_verified, like Entra ID.
	EmailUnsaid EmailCheck = iota
	// EmailVerified is an explicit yes.
	EmailVerified
	// EmailUnverified is anything else.
	EmailUnverified
)

// Person is who the provider says has signed in.
type Person struct {
	Subject    string
	Email      string
	EmailCheck EmailCheck
	Name       string
	AvatarURL  string
	Groups     []string
	// HostedDomain is the Google Workspace of the account.
	HostedDomain string
	// Claims is everything received, for the page that shows a test.
	Claims map[string]any
}

// Client talks to the providers.
type Client struct {
	http *http.Client

	mutex   sync.Mutex
	issuers map[string]knownIssuer
}

type knownIssuer struct {
	provider *oidc.Provider
	at       time.Time
}

// NewClient builds the client of the providers customers choose: every request
// goes through the egress policy, over HTTPS.
func NewClient(guard *egress.Guard) *Client {
	client := httpclientpool.NewGuardedClient(requestTimeout, guard)
	client.Transport = &boundedTransport{base: client.Transport, allowLoopback: guard == nil || guard.AllowsPrivate()}

	return &Client{http: client, issuers: map[string]knownIssuer{}}
}

// NewServerClient builds the client of the provider the administrator of the
// server chose. It is often on the private network of that server.
func NewServerClient() *Client {
	client := httpclientpool.NewClient(requestTimeout)
	client.Transport = &boundedTransport{base: client.Transport, allowHTTP: true}

	return &Client{http: client, issuers: map[string]knownIssuer{}}
}

var errNotHTTPS = errors.New("the address does not start with https://")

// boundedTransport limits what an issuer can make this server do.
type boundedTransport struct {
	base          http.RoundTripper
	allowHTTP     bool
	allowLoopback bool
}

func (t *boundedTransport) allows(target *url.URL) bool {
	return target.Scheme == "https" ||
		(target.Scheme == "http" && (t.allowHTTP || (t.allowLoopback && isLoopback(target))))
}

func (t *boundedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.allows(req.URL) {
		return nil, errNotHTTPS
	}

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(resp.Body, maxResponse), resp.Body}

	return resp, nil
}

func isLoopback(target *url.URL) bool {
	host := target.Hostname()

	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// AllowsIssuer reports whether the address can be used as an issuer at all.
func (c *Client) AllowsIssuer(issuer *url.URL) bool {
	transport, ok := c.http.Transport.(*boundedTransport)

	return ok && transport.allows(issuer)
}

// Discover reads the endpoints of an issuer. fresh ignores what is remembered.
func (c *Client) Discover(ctx context.Context, issuer string, fresh bool) (*oidc.Provider, error) {
	c.mutex.Lock()
	known, ok := c.issuers[issuer]
	c.mutex.Unlock()

	if ok && !fresh && time.Since(known.at) < issuerTTL {
		return known.provider, nil
	}

	ctx = oidc.ClientContext(ctx, c.http)
	provider, err := oidc.NewProvider(ctx, issuer)

	// Providers disagree on the trailing slash of their own issuer (Authentik
	// adds it, Keycloak does not): accept it as the only difference. The ID
	// tokens are still checked against the advertised form.
	var mismatch *oidc.IssuerMismatchError
	if errors.As(err, &mismatch) && strings.TrimSuffix(mismatch.Discovered, "/") == strings.TrimSuffix(issuer, "/") {
		provider, err = oidc.NewProvider(ctx, mismatch.Discovered)
	}

	if err != nil {
		return nil, discoveryError(err)
	}

	c.mutex.Lock()
	defer c.mutex.Unlock()

	maps.DeleteFunc(c.issuers, func(_ string, old knownIssuer) bool { return time.Since(old.at) >= issuerTTL })
	c.issuers[issuer] = knownIssuer{provider: provider, at: time.Now()}

	return provider, nil
}

func discoveryError(err error) *Error {
	var (
		mismatch *oidc.IssuerMismatchError
		network  *url.Error
	)

	switch {
	case errors.As(err, &mismatch):
		return &Error{Reason: ReasonIssuerMismatch, Detail: clip(mismatch.Discovered), err: err}
	case errors.Is(err, egress.ErrDenied):
		return &Error{Reason: ReasonIssuerPrivate, err: err}
	case errors.As(err, &network):
		return &Error{Reason: ReasonIssuerUnreachable, Detail: clip(network.Err.Error()), err: err}
	}

	// "404 Not Found: <body>": the body is not ours to show.
	detail, _, _ := strings.Cut(err.Error(), ": ")
	if detail == "" || detail[0] < '1' || detail[0] > '5' {
		detail = ""
	}

	return &Error{Reason: ReasonIssuerInvalid, Detail: clip(detail), err: err}
}

func clip(text string) string {
	text = strings.ToValidUTF8(text, "")
	if len(text) > maxDetailLen {
		return strings.ToValidUTF8(text[:maxDetailLen], "") + "…"
	}

	return text
}

// NewFlow starts a sign-in.
func NewFlow() *Flow {
	return &Flow{State: oauth2.GenerateVerifier(), Nonce: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier()}
}

// AuthorizeURL is where the browser goes to sign in.
func (c *Client) AuthorizeURL(ctx context.Context, provider *Provider, flow *Flow, loginHint string) (string, error) {
	issuer, err := c.Discover(ctx, provider.Settings.Issuer, false)
	if err != nil {
		return "", err
	}

	options := []oauth2.AuthCodeOption{oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)}
	if loginHint != "" {
		options = append(options, oauth2.SetAuthURLParam("login_hint", loginHint))
	}

	return provider.config(issuer).AuthCodeURL(flow.State, options...), nil
}

func (p *Provider) config(issuer *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID: p.Settings.ClientID, ClientSecret: p.ClientSecret,
		Endpoint: issuer.Endpoint(), RedirectURL: p.RedirectURL, Scopes: scopes(p.Settings.Scopes),
	}
}

func scopes(configured string) []string {
	list := strings.Fields(configured)
	if len(list) == 0 {
		return []string{oidc.ScopeOpenID, claimEmail, "profile"}
	}

	if slices.Contains(list, oidc.ScopeOpenID) {
		return list
	}

	return append([]string{oidc.ScopeOpenID}, list...)
}

// Finish trades the code of a callback for the person who signed in. The
// signature, issuer, audience, expiry and nonce of the ID token are checked.
func (c *Client) Finish(ctx context.Context, provider *Provider, flow *Flow, code string) (*Person, error) {
	issuer, err := c.Discover(ctx, provider.Settings.Issuer, false)
	if err != nil {
		return nil, err
	}

	ctx = oidc.ClientContext(ctx, c.http)

	var options []oauth2.AuthCodeOption
	if flow.Verifier != "" {
		options = append(options, oauth2.VerifierOption(flow.Verifier))
	}

	token, err := provider.config(issuer).Exchange(ctx, code, options...)
	if err != nil {
		return nil, exchangeError(err)
	}

	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		return nil, &Error{Reason: ReasonTokenInvalid, Detail: "the answer has no ID token"}
	}

	idToken, err := issuer.Verifier(&oidc.Config{ClientID: provider.Settings.ClientID}).Verify(ctx, raw)
	if err != nil {
		return nil, &Error{Reason: ReasonTokenInvalid, Detail: clip(err.Error()), err: err}
	}

	if flow.Nonce != "" && idToken.Nonce != flow.Nonce {
		return nil, &Error{Reason: ReasonTokenInvalid, Detail: "the ID token does not carry the nonce of this sign-in"}
	}

	claims := map[string]any{}
	if err = idToken.Claims(&claims); err != nil {
		return nil, &Error{Reason: ReasonTokenInvalid, Detail: "the ID token cannot be read", err: err}
	}

	person := readPerson(provider.Settings, idToken.Subject, claims)

	if person.Email == "" || provider.NeedsGroups ||
		(provider.NeedsVerifiedEmail && person.EmailCheck != EmailVerified) {
		person.complete(provider.Settings, userInfo(ctx, issuer, token, idToken.Subject))
	}

	if person.Name == "" {
		person.Name = person.Email
	}

	return person, nil
}

func exchangeError(err error) *Error {
	var refused *oauth2.RetrieveError
	if !errors.As(err, &refused) {
		if errors.Is(err, egress.ErrDenied) {
			return &Error{Reason: ReasonIssuerPrivate, err: err}
		}

		return &Error{Reason: ReasonIssuerUnreachable, Detail: "the token endpoint did not answer", err: err}
	}

	// The description is the most useful line there is: Entra ID says there that
	// the secret has expired, or that its ID was pasted instead of its value.
	detail := clip(strings.TrimSpace(refused.ErrorCode + " " + refused.ErrorDescription))

	unauthorized := refused.Response != nil && refused.Response.StatusCode == http.StatusUnauthorized
	if refused.ErrorCode == "invalid_client" || refused.ErrorCode == "unauthorized_client" || unauthorized {
		return &Error{Reason: ReasonSecretRefused, Detail: detail, err: err}
	}

	return &Error{Reason: ReasonCodeRefused, Detail: detail, err: err}
}

func readPerson(settings *models.SSOSettings, subject string, claims map[string]any) *Person {
	return &Person{
		Subject: subject, Email: claimText(claims, orDefault(settings.EmailClaim, claimEmail)),
		EmailCheck: emailCheck(claims), Name: claimText(claims, orDefault(settings.NameClaim, claimName)),
		AvatarURL:    claimText(claims, orDefault(settings.AvatarClaim, claimPicture)),
		Groups:       readGroups(claims[orDefault(settings.GroupsClaim, DefaultGroupsClaim)]),
		HostedDomain: claimText(claims, claimHostedDomain),
		Claims:       claims,
	}
}

// complete adds what the ID token lacks from the userinfo endpoint. The address
// of the ID token wins, and the verification only counts for that same
// address: this answer can never verify an address it did not give.
func (p *Person) complete(settings *models.SSOSettings, claims map[string]any) {
	if claims == nil {
		return
	}

	other := readPerson(settings, p.Subject, claims)

	switch {
	case p.Email == "":
		p.Email, p.EmailCheck = other.Email, other.EmailCheck
	case p.EmailCheck != EmailVerified && strings.EqualFold(p.Email, other.Email) && other.EmailCheck != EmailUnsaid:
		p.EmailCheck = other.EmailCheck
	}

	p.Name = orDefault(p.Name, other.Name)

	for _, group := range other.Groups {
		if !slices.Contains(p.Groups, group) {
			p.Groups = append(p.Groups, group)
		}
	}

	for name, value := range claims {
		if _, known := p.Claims[name]; !known {
			p.Claims[name] = value
		}
	}
}

// userInfo reads the userinfo endpoint. Best effort: no endpoint, an error or
// an answer about somebody else (OIDC Core 5.3.2) gives nothing.
func userInfo(ctx context.Context, issuer *oidc.Provider, token *oauth2.Token, subject string) map[string]any {
	if issuer.UserInfoEndpoint() == "" {
		return nil
	}

	info, err := issuer.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		slog.WarnContext(ctx, "OIDC userinfo request failed, using the ID token claims only", "error", err)

		return nil
	}

	if info.Subject != subject {
		slog.WarnContext(ctx, "OIDC userinfo subject differs from the ID token's, ignoring its claims")

		return nil
	}

	var claims map[string]any
	if err = info.Claims(&claims); err != nil {
		return nil
	}

	return claims
}

func orDefault(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}

	return fallback
}

func claimText(claims map[string]any, name string) string {
	text, _ := claims[name].(string)

	return strings.TrimSpace(text)
}

// emailCheck reads email_verified: true, or the text "true" that some
// providers send (AWS Cognito, some ADFS). Any other value is a no.
func emailCheck(claims map[string]any) EmailCheck {
	switch value := claims[claimEmailVerified].(type) {
	case nil:
		return EmailUnsaid
	case bool:
		if value {
			return EmailVerified
		}
	case string:
		if strings.EqualFold(value, "true") {
			return EmailVerified
		}
	}

	return EmailUnverified
}

// readGroups reads a groups claim: a list, one name, or names separated by spaces.
func readGroups(value any) []string {
	var groups []string

	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if name, ok := item.(string); ok && strings.TrimSpace(name) != "" {
				groups = append(groups, strings.TrimSpace(name))
			}
		}
	case string:
		groups = strings.Fields(typed)
	}

	return groups
}

const errorAccessDenied = "access_denied"

// CallbackError returns the error a provider sent the person back with, nil
// when there is none.
func CallbackError(query url.Values) *Error {
	detail := query.Get("error")
	if detail == "" {
		return nil
	}

	if description := query.Get("error_description"); description != "" {
		detail += ": " + description
	}

	return &Error{Reason: ReasonProviderError, Detail: clip(detail)}
}

// Canceled reports whether somebody changed their mind at the provider. Okta
// and Entra ID also deny those who were not given the application, and say so.
func Canceled(query url.Values) bool {
	return query.Get("error") == errorAccessDenied && query.Get("error_description") == ""
}

// AsError returns the failure of the provider in err, or a generic one.
func AsError(err error) *Error {
	var failure *Error
	if errors.As(err, &failure) {
		return failure
	}

	return &Error{Reason: ReasonProviderError, Detail: "", err: fmt.Errorf("sign-in: %w", err)}
}
