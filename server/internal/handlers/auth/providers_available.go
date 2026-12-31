package auth

import (
	"context"
	"net/http"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/systemconfig"
)

// ProvidersHandler handles the available auth providers endpoint.
type ProvidersHandler struct {
	base.HandlerBase
	cfg            *config.Config
	passkeyEnabled func() bool
	localLogin     func(ctx context.Context) bool
	connections    SignInConnections
}

// NewProvidersHandler creates a new providers handler. When passkeyEnabled
// is non-nil it's queried each request — supports the case where WebAuthn
// is configured but disabled at runtime (e.g. base URL is not https).
func NewProvidersHandler(cfg *config.Config, passkeyEnabled func() bool) *ProvidersHandler {
	if passkeyEnabled == nil {
		passkeyEnabled = func() bool { return false }
	}

	return &ProvidersHandler{
		HandlerBase:    base.NewHandlerBase(cfg),
		cfg:            cfg,
		passkeyEnabled: passkeyEnabled,
		localLogin: func(ctx context.Context) bool {
			return systemconfig.ResolveLocalLogin(ctx, nil, cfg).Enabled
		},
	}
}

// SetLocalLoginResolver replaces the env-and-config-only local-login lookup
// with one that also reads the DB parameter (Service.LocalLoginEnabled).
func (h *ProvidersHandler) SetLocalLoginResolver(resolve func(ctx context.Context) bool) {
	if resolve != nil {
		h.localLogin = resolve
	}
}

// SetConnectionResolver wires the identity providers of the organizations.
func (h *ProvidersHandler) SetConnectionResolver(connections SignInConnections) {
	h.connections = connections
}

// SignInConnections says which identity providers of the organizations the
// sign-in page offers (spec 2026-12-31-01).
type SignInConnections interface {
	// SignInOption returns the one of an organization, false when it has none.
	SignInOption(ctx context.Context, orgSlug string) (ProviderInfo, bool)
	// InUse reports whether any organization has one.
	InUse(ctx context.Context) bool
}

// ProviderInfo represents an available auth provider.
type ProviderInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// LoginURL starts the sign-in with the identity provider of an organization
	// (type "org"). The other providers have a fixed one.
	LoginURL string `json:"loginUrl,omitempty"`
}

// ProvidersResponse is the response for the providers endpoint.
type ProvidersResponse struct {
	Data                []ProviderInfo `json:"data"`
	RegistrationEnabled bool           `json:"registrationEnabled"`
	PasskeysEnabled     bool           `json:"passkeysEnabled"`
	// LocalLogin is false while local password login is switched off: the
	// login page then hides the email/password form, the forgot-password
	// and the sign-up links.
	LocalLogin bool `json:"localLogin"`
	// SSOLookup is true when an organization of this server has its own identity
	// provider: the login page then offers to find it from an email address
	// (POST /auth/sso/lookup).
	SSOLookup bool `json:"ssoLookup"`
}

// ListProviders returns which auth providers are configured, and whether the
// email/password form is offered (localLogin, spec 2026-11-21-02). With ?org=,
// the identity provider of that organization comes first.
func (h *ProvidersHandler) ListProviders(writer http.ResponseWriter, req *http.Request) error {
	sso := h.cfg.SSOProviders()
	providers := make([]ProviderInfo, 0, len(sso)+1)
	ssoLookup := false

	if h.connections != nil {
		ssoLookup = h.connections.InUse(req.Context())

		if orgSlug := req.URL.Query().Get("org"); orgSlug != "" && ssoLookup {
			if option, ok := h.connections.SignInOption(req.Context(), orgSlug); ok {
				providers = append(providers, option)
			}
		}
	}

	for i := range sso {
		providers = append(providers, ProviderInfo{Name: sso[i].Name, Type: sso[i].Type})
	}

	localLogin := h.localLogin(req.Context())

	return h.WriteJSON(writer, http.StatusOK, ProvidersResponse{
		Data: providers,
		// Self-registration creates a password account: off with local login.
		RegistrationEnabled: localLogin && h.cfg.Auth.RegistrationEmailPattern != "",
		PasskeysEnabled:     h.passkeyEnabled(),
		LocalLogin:          localLogin,
		SSOLookup:           ssoLookup,
	})
}
