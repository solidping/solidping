// Package sso serves single sign-on with OpenID Connect (spec 2026-12-31-01):
// the mail domains the organizations proved they own, the connections of the
// organizations and of the server, and the sign-in through them.
package sso

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
)

// ErrOrganizationNotFound means that the organization of the path does not exist.
var ErrOrganizationNotFound = errors.New("organization not found")

// Options are the dependencies of the service.
type Options struct {
	DB     db.Service
	Jobs   jobsvc.Service
	Config *config.Config
	Auth   *auth.Service
	// Resolver looks the TXT records up.
	Resolver *idp.Resolver
	Secrets  idp.Secrets
	// Providers talks to the providers of the organizations.
	Providers *idp.Client
	// ServerProviders talks to the one of the server.
	ServerProviders *idp.Client
}

// Service manages the connections and signs people in.
type Service struct {
	Options

	// locks serializes the changes of one organization.
	locks sync.Map
	// inUse is the last answer of InUse.
	inUse atomic.Pointer[inUseAnswer]
}

// providerTypeOrg is the type of a connection among the sign-in providers.
const providerTypeOrg = "org"

// NewService constructs a Service.
func NewService(opts *Options) *Service {
	return &Service{Options: *opts}
}

func (s *Service) lock(orgUID string) func() {
	value, _ := s.locks.LoadOrStore(orgUID, &sync.Mutex{})
	mutex, _ := value.(*sync.Mutex)
	mutex.Lock()

	return mutex.Unlock
}

func (s *Service) org(ctx context.Context, slug string) (*models.Organization, error) {
	if slug == serverScope {
		return &models.Organization{Slug: serverScope}, nil
	}

	org, err := s.DB.GetOrganizationBySlug(ctx, slug)
	if err != nil || org == nil {
		return nil, ErrOrganizationNotFound
	}

	return org, nil
}

func (s *Service) notifier() *idp.Notifier {
	return &idp.Notifier{DB: s.DB, Jobs: s.Jobs, BaseURL: s.Config.Server.BaseURL, Logger: slog.Default()}
}

// connection reads the connection of an organization, nil when it has none.
func (s *Service) connection(ctx context.Context, orgUID string) (*models.SSOConnection, error) {
	connection, err := s.DB.GetSSOConnection(ctx, orgUID)

	// The environment can set the provider of the server up on its own.
	if errors.Is(err, sql.ErrNoRows) && orgUID == "" && s.serverActive() {
		connection, err = auth.ServerConnection(ctx, s.DB, s.Config)
	}

	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // no connection is a normal answer
	}

	if err != nil {
		return nil, fmt.Errorf("get the connection: %w", err)
	}

	return connection, nil
}

func (s *Service) callbackURL(connectionUID string) string {
	return s.Config.Server.BaseURL + "/api/v1/auth/sso/" + url.PathEscape(connectionUID) + "/callback"
}

// provider builds what a sign-in needs from the live settings, or from the
// draft.
func (s *Service) provider(
	ctx context.Context, connection *models.SSOConnection, draft bool,
) (*idp.Provider, error) {
	if connection.OrgUID() == "" {
		return s.serverProvider(ctx, connection, draft)
	}

	settings, sealed := connection.Settings, connection.ClientSecret

	if draft {
		settings = connection.DraftSettings

		if connection.DraftClientSecret != nil {
			sealed = connection.DraftClientSecret
		}
	}

	if settings == nil || sealed == nil {
		return nil, ErrNoConnection
	}

	secret, err := s.Secrets.Open(ctx, connection.OrgUID(), *sealed)
	if err != nil {
		return nil, err
	}

	return &idp.Provider{
		Settings: settings, ClientSecret: secret, RedirectURL: s.callbackURL(connection.UID),
	}, nil
}

// sameApplication reports whether two settings name the same application of the
// same provider: a sub, and a client secret, only mean something there.
func sameApplication(one, other *models.SSOSettings) bool {
	return one != nil && other != nil && one.ClientID == other.ClientID && sameIssuer(one.Issuer, other.Issuer)
}

func sameIssuer(one, other string) bool {
	return strings.TrimSuffix(one, "/") == strings.TrimSuffix(other, "/")
}
