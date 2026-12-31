package scim

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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

	tokenPrefixShown = 8
	maxTokenNameLen  = 100

	// accountName is what the audit log shows as the author of the changes.
	accountName = "Identity provider (SCIM)"

	// lastUseResolution bounds the writes of last_active_at: an identity
	// provider sends its changes in bursts.
	lastUseResolution = time.Minute

	basePath = "/scim/v2"

	auditKeySource      = "source"
	auditKeyEmail       = "email"
	auditKeyRole        = "role"
	auditKeyTokenPrefix = "token_prefix"
	actionAdded         = "added"
	actionRemoved       = "removed"
	auditSource         = models.MemberRoleSourceSCIM
)

// Accounts is what provisioning needs from the auth service.
type Accounts interface {
	ProvisionAccount(ctx context.Context, orgUID, address, name string) (*models.User, error)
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
	// Available is false on the hosted service, until the organization proves a
	// domain. A connection that exists goes on without: people can be removed,
	// nobody new is added.
	Available bool `json:"available"`
	// Enabled is true from the first token until Disconnect, also when every
	// token was revoked: the teams stay managed by the identity provider.
	Enabled bool `json:"enabled"`
	// BaseURL is the address to give to the identity provider.
	BaseURL   string     `json:"baseUrl"`
	CreatedAt *time.Time `json:"createdAt,omitempty"`
	// Users counts the people the identity provider gives access to, Groups the
	// teams it manages.
	Users  int `json:"users"`
	Groups int `json:"groups"`
	// Tokens lists the tokens that were not revoked, newest first. The expired
	// ones are there too: they explain why the identity provider is refused.
	Tokens []TokenInfo `json:"tokens"`
}

// TokenInfo describes a token, never its value.
type TokenInfo struct {
	UID        string     `json:"uid"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

// CreateTokenRequest names a new token.
type CreateTokenRequest struct {
	Name string `json:"name"`
	// ExpiresAt is when the token stops working. Absent means never.
	ExpiresAt *time.Time `json:"expiresAt"`
}

// TokenResponse carries a new token, returned once.
type TokenResponse struct {
	TokenInfo

	Token string `json:"token"`
}

// available reports whether the organization can connect an identity provider.
// On the hosted service, the provider only decides for the domains the
// organization proved, so it needs one.
func (s *Service) available(ctx context.Context, orgUID string) (bool, error) {
	if s.cfg.Deployment.Mode != config.DeploymentModeSaaS {
		return true, nil
	}

	domains, err := s.db.ListOrgDomains(ctx, orgUID)
	if err != nil {
		return false, fmt.Errorf("list the domains: %w", err)
	}

	return slices.ContainsFunc(domains, func(domain *models.OrgDomain) bool {
		return domain.VerifiedAt != nil
	}), nil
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
	available, err := s.available(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	resp := &StatusResponse{Available: available, BaseURL: s.baseURL(org), Tokens: []TokenInfo{}}

	account, err := s.db.GetSCIMAccount(ctx, org.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return resp, nil
	}

	if err != nil {
		return nil, err
	}

	resp.Enabled = true
	resp.CreatedAt = &account.CreatedAt

	tokens, err := s.db.ListUserTokensByType(ctx, account.UID, models.TokenTypeSCIM)
	if err != nil {
		return nil, err
	}

	for _, token := range tokens {
		resp.Tokens = append(resp.Tokens, tokenInfo(token))
	}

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

func tokenInfo(token *models.UserToken) TokenInfo {
	return TokenInfo{
		UID: token.UID, Name: auth.PATName(token),
		CreatedAt: token.CreatedAt, ExpiresAt: token.ExpiresAt, LastUsedAt: token.LastActiveAt,
	}
}

func (r *CreateTokenRequest) validate(now time.Time) error {
	r.Name = strings.TrimSpace(r.Name)

	switch {
	case r.Name == "":
		return fmt.Errorf("%w: a name is required", ErrInvalidToken)
	case utf8.RuneCountInString(r.Name) > maxTokenNameLen:
		return fmt.Errorf("%w: the name is longer than %d characters", ErrInvalidToken, maxTokenNameLen)
	case r.ExpiresAt != nil && !r.ExpiresAt.After(now):
		return fmt.Errorf("%w: the expiration date is in the past", ErrInvalidToken)
	default:
		return nil
	}
}

// CreateToken creates a token for the identity provider. The first one connects
// it. The others keep working: a token is replaced by creating the next one,
// giving it to the identity provider, then revoking the previous one.
func (s *Service) CreateToken(
	ctx context.Context, orgSlug, actorUID string, req CreateTokenRequest,
) (*TokenResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	available, err := s.available(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	if !available {
		return nil, ErrUnavailable
	}

	if err = req.validate(time.Now()); err != nil {
		return nil, err
	}

	secret := make([]byte, tokenBytes)
	if _, err = rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate the SCIM token: %w", err)
	}

	account, err := s.ensureAccount(ctx, org)
	if err != nil {
		return nil, err
	}

	value := tokenPrefix + hex.EncodeToString(secret)
	token := models.NewUserToken(account.UID, &org.UID, value, models.TokenTypeSCIM)
	token.ExpiresAt = req.ExpiresAt
	token.Properties = models.JSONMap{"name": req.Name}

	if actorUID != "" {
		token.Properties["created_by"] = actorUID
	}

	if err = s.db.CreateUserToken(ctx, token); err != nil {
		return nil, fmt.Errorf("create the SCIM token: %w", err)
	}

	payload := models.JSONMap{auditKeyTokenPrefix: value[:len(tokenPrefix)+tokenPrefixShown]}
	if token.ExpiresAt != nil {
		payload["expires_at"] = token.ExpiresAt.UTC().Format(time.RFC3339)
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeOrgSCIMTokenCreated, tokenTarget(token), payload)

	return &TokenResponse{TokenInfo: tokenInfo(token), Token: value}, nil
}

// ensureAccount returns the service account of the identity provider, creating
// it with the first token.
func (s *Service) ensureAccount(ctx context.Context, org *models.Organization) (*models.User, error) {
	defer s.lock(org.UID)()

	account, err := s.db.GetSCIMAccount(ctx, org.UID)
	if err == nil {
		return account, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("get the SCIM account: %w", err)
	}

	account = models.NewServiceAccount(org.UID, models.ServiceAccountSCIM, accountName)

	if createErr := s.db.CreateUser(ctx, account); createErr != nil {
		// Another replica may have created it in the meantime.
		if account, err = s.db.GetSCIMAccount(ctx, org.UID); err == nil {
			return account, nil
		}

		return nil, fmt.Errorf("create the SCIM account: %w", createErr)
	}

	return account, nil
}

// RevokeToken ends one token at once. The identity provider stays connected,
// even without any token left.
func (s *Service) RevokeToken(ctx context.Context, orgSlug, tokenUID string) error {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return err
	}

	account, err := s.db.GetSCIMAccount(ctx, org.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotConnected
	}

	if err != nil {
		return err
	}

	tokens, err := s.db.ListUserTokensByType(ctx, account.UID, models.TokenTypeSCIM)
	if err != nil {
		return err
	}

	for _, token := range tokens {
		if token.UID != tokenUID {
			continue
		}

		revoked, deleteErr := s.db.DeleteUserToken(ctx, token.UID)
		if deleteErr != nil {
			return deleteErr
		}

		if revoked {
			audit.Record(ctx, s.db, org.UID, models.EventTypeOrgSCIMTokenRevoked, tokenTarget(token), nil)
		}

		return nil
	}

	return ErrTokenNotFound
}

func tokenTarget(token *models.UserToken) audit.Target {
	return audit.Target{Type: "token", UID: token.UID, Name: auth.PATName(token)}
}

// Disconnect ends the connection. Members and teams stay, managed by hand.
func (s *Service) Disconnect(ctx context.Context, orgSlug string) error {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return err
	}

	if _, err = s.db.GetSCIMAccount(ctx, org.UID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotConnected
		}

		return err
	}

	defer s.lock(org.UID)()

	if err = s.db.DisconnectSCIM(ctx, org.UID); err != nil {
		return err
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeOrgSCIMDisconnected, orgTarget(org), nil)

	return nil
}

func orgTarget(org *models.Organization) audit.Target {
	return audit.Target{Type: "organization", UID: org.UID, Name: org.Name}
}

// Authenticate returns the organization of a request of the identity provider,
// and the service account that is the author of its changes.
// Every failure is the same error: an answer that tells an unknown organization
// from a wrong token would name the organizations of the server.
//
// The domains are not checked here: an organization that lost its last one must
// still be able to take access away. ProvisionAccount adds nobody new.
func (s *Service) Authenticate(
	ctx context.Context, orgSlug, value string,
) (*models.Organization, *models.User, error) {
	if value == "" {
		return nil, nil, ErrUnauthorized
	}

	org, err := s.orgOfAddress(ctx, orgSlug)
	if err != nil {
		return nil, nil, unauthorizedIfMissing(err)
	}

	token, err := s.db.GetUserTokenByToken(ctx, value)
	if err != nil {
		return nil, nil, unauthorizedIfMissing(err)
	}

	account, err := s.db.GetSCIMAccount(ctx, org.UID)
	if err != nil {
		return nil, nil, unauthorizedIfMissing(err)
	}

	now := time.Now()
	expired := token.ExpiresAt != nil && !now.Before(*token.ExpiresAt)

	// The type first: no other token of the server opens SCIM.
	if token.Type != models.TokenTypeSCIM || token.UserUID != account.UID || expired {
		return nil, nil, ErrUnauthorized
	}

	if token.LastActiveAt == nil || now.Sub(*token.LastActiveAt) >= lastUseResolution {
		if touchErr := s.db.UpdateUserToken(ctx, token.UID, models.UserTokenUpdate{LastActiveAt: &now}); touchErr != nil {
			slog.WarnContext(ctx, "cannot record the last use of the SCIM token", "orgUID", org.UID, "error", touchErr)
		}
	}

	return org, account, nil
}

// orgOfAddress finds an organization by the slug the identity provider was
// given, which may have changed since.
func (s *Service) orgOfAddress(ctx context.Context, slug string) (*models.Organization, error) {
	org, err := s.db.GetOrganizationBySlug(ctx, slug)
	if errors.Is(err, sql.ErrNoRows) {
		org, err = s.db.GetOrganizationByPreviousSlug(ctx, slug)
	}

	if err == nil && org == nil {
		return nil, sql.ErrNoRows
	}

	return org, err
}

func unauthorizedIfMissing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnauthorized
	}

	return err
}
