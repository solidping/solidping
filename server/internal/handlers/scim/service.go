package scim

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
)

const (
	// tokenPrefix makes the token recognizable, by people and secret scanners.
	tokenPrefix = "scim_"
	tokenBytes  = 32

	// lastUseResolution bounds the writes of last_used_at: an identity
	// provider sends its changes in bursts.
	lastUseResolution = time.Minute

	basePath = "/scim/v2"

	auditKeySource = "source"
	auditKeyEmail  = "email"
	auditKeyRole   = "role"
	auditSource    = models.MemberRoleSourceSCIM
)

// Accounts is what provisioning needs from the auth service.
type Accounts interface {
	ProvisionAccount(ctx context.Context, address, name string) (*models.User, error)
	CheckMembershipSlot(ctx context.Context, orgUID string) error
	RevokeOrgTokens(ctx context.Context, orgUID, userUID string) error
	NotifySCIM(ctx context.Context, org *models.Organization, notice *auth.SCIMNotice)
}

// Service manages the members and the teams of an organization for its
// identity provider.
type Service struct {
	db       db.Service
	accounts Accounts
	cfg      *config.Config

	// locks serializes the changes of one organization: identity providers
	// send several at once, and each one reads before it writes.
	locks sync.Map
}

// NewService constructs a Service.
func NewService(dbService db.Service, accounts Accounts, cfg *config.Config) *Service {
	return &Service{db: dbService, accounts: accounts, cfg: cfg}
}

// StatusResponse describes the connection of an organization.
type StatusResponse struct {
	// Available is false on the hosted service.
	Available bool `json:"available"`
	Enabled   bool `json:"enabled"`
	// BaseURL is the address to give to the identity provider.
	BaseURL    string     `json:"baseUrl"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	// Users counts the people the identity provider gives access to, Groups the
	// teams it manages.
	Users  int `json:"users"`
	Groups int `json:"groups"`
}

// TokenResponse carries a new token, returned once.
type TokenResponse struct {
	StatusResponse

	Token string `json:"token"`
}

func (s *Service) available() bool {
	return s.cfg.Deployment.Mode != config.DeploymentModeSaaS
}

func (s *Service) baseURL(org *models.Organization) string {
	return strings.TrimSuffix(s.cfg.Server.BaseURL, "/") + "/api/v1/orgs/" + org.Slug + basePath
}

func (s *Service) lock(orgUID string) func() {
	value, _ := s.locks.LoadOrStore(orgUID, &sync.Mutex{})
	mutex, _ := value.(*sync.Mutex)
	mutex.Lock()

	return mutex.Unlock
}

func (s *Service) org(ctx context.Context, slug string) (*models.Organization, error) {
	org, err := s.db.GetOrganizationBySlug(ctx, slug)
	if err != nil || org == nil {
		return nil, ErrOrganizationNotFound
	}

	return org, nil
}

// Status describes the connection of the organization.
func (s *Service) Status(ctx context.Context, orgSlug string) (*StatusResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	return s.status(ctx, org)
}

func (s *Service) status(ctx context.Context, org *models.Organization) (*StatusResponse, error) {
	resp := &StatusResponse{Available: s.available(), BaseURL: s.baseURL(org)}

	conn, err := s.db.GetSCIMConnection(ctx, org.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return resp, nil
	}

	if err != nil {
		return nil, err
	}

	resp.Enabled = true
	resp.CreatedAt = &conn.CreatedAt
	resp.LastUsedAt = conn.LastUsedAt

	users, err := s.db.ListSCIMUsers(ctx, org.UID, db.SCIMUserFilter{})
	if err != nil {
		return nil, err
	}

	for _, user := range users {
		if user.Active {
			resp.Users++
		}
	}

	teams, err := s.db.ListTeams(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	for _, team := range teams {
		if team.SCIMManaged {
			resp.Groups++
		}
	}

	return resp, nil
}

// CreateToken connects an identity provider, or replaces its token. The
// previous token stops working at once.
func (s *Service) CreateToken(ctx context.Context, orgSlug, actorUID string) (*TokenResponse, error) {
	if !s.available() {
		return nil, ErrUnavailable
	}

	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	secret := make([]byte, tokenBytes)
	if _, err = rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate the SCIM token: %w", err)
	}

	token := tokenPrefix + hex.EncodeToString(secret)
	now := time.Now()
	conn := &models.SCIMConnection{
		OrganizationUID: org.UID,
		TokenHash:       models.HashUserToken(token),
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	if actorUID != "" {
		conn.CreatedByUID = &actorUID
	}

	if err = s.db.SetSCIMConnection(ctx, conn); err != nil {
		return nil, err
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeOrgSCIMTokenCreated, orgTarget(org), nil)

	status, err := s.status(ctx, org)
	if err != nil {
		return nil, err
	}

	return &TokenResponse{StatusResponse: *status, Token: token}, nil
}

// Disconnect ends the connection. Members and teams stay, managed by hand.
func (s *Service) Disconnect(ctx context.Context, orgSlug string) error {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return err
	}

	if _, err = s.db.GetSCIMConnection(ctx, org.UID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotConnected
		}

		return err
	}

	defer s.lock(org.UID)()

	if err = s.db.DeleteSCIMConnection(ctx, org.UID); err != nil {
		return err
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeOrgSCIMDisconnected, orgTarget(org), nil)

	return nil
}

func orgTarget(org *models.Organization) audit.Target {
	return audit.Target{Type: "organization", UID: org.UID, Name: org.Name}
}

// Authenticate returns the organization of a request of the identity provider.
// Every failure is the same error: an answer that tells an unknown organization
// from a wrong token would name the organizations of the server.
func (s *Service) Authenticate(ctx context.Context, orgSlug, token string) (*models.Organization, error) {
	if token == "" || !s.available() {
		return nil, ErrUnauthorized
	}

	org, err := s.db.GetOrganizationBySlug(ctx, orgSlug)
	if errors.Is(err, sql.ErrNoRows) {
		// The slug may have changed since the identity provider was set up.
		org, err = s.db.GetOrganizationByPreviousSlug(ctx, orgSlug)
	}

	if errors.Is(err, sql.ErrNoRows) || (err == nil && org == nil) {
		return nil, ErrUnauthorized
	}

	if err != nil {
		return nil, err
	}

	conn, err := s.db.GetSCIMConnection(ctx, org.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}

	if err != nil {
		return nil, err
	}

	if subtle.ConstantTimeCompare([]byte(models.HashUserToken(token)), []byte(conn.TokenHash)) != 1 {
		return nil, ErrUnauthorized
	}

	now := time.Now()
	if conn.LastUsedAt == nil || now.Sub(*conn.LastUsedAt) >= lastUseResolution {
		if touchErr := s.db.TouchSCIMConnection(ctx, org.UID, now); touchErr != nil {
			slog.WarnContext(ctx, "cannot record the last use of the SCIM token", "orgUID", org.UID, "error", touchErr)
		}
	}

	return org, nil
}
