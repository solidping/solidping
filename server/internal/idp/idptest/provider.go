// Package idptest is an OpenID Connect provider for tests. It checks what a
// real one checks: the client, its secret, the redirect URI and PKCE.
package idptest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	josejwk "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

const (
	// ClientID is the application the provider knows.
	ClientID = "solidping"
	// ClientSecret is its secret, until RotateSecret.
	ClientSecret = "s3cret-of-acme"

	keyID   = "test-key"
	keyBits = 2048
)

// Provider is a provider where one person is signed in at a time.
type Provider struct {
	t      testing.TB
	server *httptest.Server
	key    *rsa.PrivateKey

	mutex    sync.Mutex
	person   map[string]any
	userInfo map[string]any
	edit     func(claims jwt.MapClaims)
	secret   string
	slash    bool
	codes    map[string]url.Values
}

// New starts a provider.
func New(tb testing.TB) *Provider {
	tb.Helper()

	key, err := rsa.GenerateKey(rand.Reader, keyBits)
	require.NoError(tb, err)

	provider := &Provider{t: tb, key: key, secret: ClientSecret, codes: map[string]url.Values{}}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", provider.discovery)
	mux.HandleFunc("/jwks", provider.keys)
	mux.HandleFunc("/authorize", provider.authorize)
	mux.HandleFunc("/token", provider.token)
	mux.HandleFunc("/userinfo", provider.serveUserInfo)

	provider.server = httptest.NewServer(mux)
	tb.Cleanup(provider.server.Close)

	return provider
}

// Issuer is the address of the provider.
func (p *Provider) Issuer() string { return p.server.URL }

// AddSlash makes the provider name itself with a trailing slash, like Authentik.
func (p *Provider) AddSlash() {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	p.slash = true
}

// name is the issuer in the discovery document and in the ID tokens. The mutex
// is held.
func (p *Provider) name() string {
	if p.slash {
		return p.server.URL + "/"
	}

	return p.server.URL
}

// SignInAs sets the claims of the person signed in at the provider.
func (p *Provider) SignInAs(claims map[string]any) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	p.person = claims
}

// UserInfo sets what the userinfo endpoint answers, nil for a 404.
func (p *Provider) UserInfo(claims map[string]any) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	p.userInfo = claims
}

// Edit changes the claims of the ID token just before it is signed.
func (p *Provider) Edit(edit func(claims jwt.MapClaims)) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	p.edit = edit
}

// RotateSecret makes the provider refuse the former client secret.
func (p *Provider) RotateSecret(secret string) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	p.secret = secret
}

// Visit does what the browser does at the provider: it opens the authorization
// address, and returns the callback the provider sends it to.
func (p *Provider) Visit(authorizeURL string) *url.URL {
	p.t.Helper()

	browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	req, err := http.NewRequestWithContext(p.t.Context(), http.MethodGet, authorizeURL, nil)
	require.NoError(p.t, err)

	resp, err := browser.Do(req)
	require.NoError(p.t, err)
	require.NoError(p.t, resp.Body.Close())
	require.Equal(p.t, http.StatusFound, resp.StatusCode, "the provider refused %s", authorizeURL)

	callback, err := resp.Location()
	require.NoError(p.t, err)

	return callback
}

func (p *Provider) discovery(writer http.ResponseWriter, _ *http.Request) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	answer(writer, http.StatusOK, map[string]any{
		"issuer":                                p.name(),
		"authorization_endpoint":                p.server.URL + "/authorize",
		"token_endpoint":                        p.server.URL + "/token",
		"jwks_uri":                              p.server.URL + "/jwks",
		"userinfo_endpoint":                     p.server.URL + "/userinfo",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (p *Provider) keys(writer http.ResponseWriter, _ *http.Request) {
	answer(writer, http.StatusOK, josejwk.JSONWebKeySet{Keys: []josejwk.JSONWebKey{
		{Key: &p.key.PublicKey, KeyID: keyID, Algorithm: "RS256", Use: "sig"},
	}})
}

func (p *Provider) authorize(writer http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()
	if query.Get("client_id") != ClientID || query.Get("code_challenge_method") != "S256" {
		http.Error(writer, "unknown application, or no PKCE", http.StatusBadRequest)

		return
	}

	target, err := url.Parse(query.Get("redirect_uri"))
	if err != nil {
		http.Error(writer, "bad redirect_uri", http.StatusBadRequest)

		return
	}

	code := rand.Text()

	p.mutex.Lock()
	p.codes[code] = query
	p.mutex.Unlock()

	target.RawQuery = url.Values{"code": {code}, "state": {query.Get("state")}}.Encode()
	http.Redirect(writer, req, target.String(), http.StatusFound)
}

func (p *Provider) token(writer http.ResponseWriter, req *http.Request) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	clientID, secret, basic := req.BasicAuth()
	if !basic {
		clientID, secret = req.FormValue("client_id"), req.FormValue("client_secret")
	}

	if clientID != ClientID || secret != p.secret {
		answer(writer, http.StatusUnauthorized, map[string]any{
			"error": "invalid_client", "error_description": "The client secret is wrong",
		})

		return
	}

	asked, known := p.codes[req.FormValue("code")]
	delete(p.codes, req.FormValue("code"))

	sum := sha256.Sum256([]byte(req.FormValue("code_verifier")))
	if !known || req.FormValue("redirect_uri") != asked.Get("redirect_uri") ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != asked.Get("code_challenge") {
		answer(writer, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})

		return
	}

	claims := jwt.MapClaims{
		"iss": p.name(), "aud": ClientID, "nonce": asked.Get("nonce"),
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	}
	maps.Copy(claims, p.person)

	if p.edit != nil {
		p.edit(claims)
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = keyID

	signed, err := token.SignedString(p.key)
	if err != nil {
		http.Error(writer, err.Error(), http.StatusInternalServerError)

		return
	}

	answer(writer, http.StatusOK, map[string]any{
		"access_token": "access", "token_type": "Bearer", "expires_in": 3600, "id_token": signed,
	})
}

func (p *Provider) serveUserInfo(writer http.ResponseWriter, _ *http.Request) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	if p.userInfo == nil {
		http.Error(writer, "no userinfo", http.StatusNotFound)

		return
	}

	answer(writer, http.StatusOK, p.userInfo)
}

func answer(writer http.ResponseWriter, status int, body any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(body) //nolint:errchkjson // plain values
}
