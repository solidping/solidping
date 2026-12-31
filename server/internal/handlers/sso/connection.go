package sso

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/systemconfig"
)

var (
	// ErrNoConnection means that there is no connection, or nothing usable in it.
	ErrNoConnection = errors.New("no identity provider is connected")
	// ErrConnectionExists means that there is one already.
	ErrConnectionExists = errors.New("an identity provider is already set up")
	// ErrNotTested means that the draft has not signed anybody in yet.
	ErrNotTested = errors.New("test these settings first: they are used once a test sign-in succeeded")
	// ErrNoDraft means that nothing is being prepared.
	ErrNoDraft = errors.New("there is nothing to test or to put in use")
	// ErrConnectionRequired refuses to delete what the members must sign in with.
	ErrConnectionRequired = errors.New("the members must sign in with this identity provider: " +
		"stop requiring it first")
	// ErrSetByEnvironment refuses to delete what would still be there.
	ErrSetByEnvironment = errors.New("this identity provider is set by SP_OIDC_* or the configuration file: " +
		"remove it there")
)

const (
	defaultName  = "SSO"
	maxNameLen   = 100
	maxClaimLen  = 200
	maxClientLen = 1000
	maxScopesLen = 500
	maxSecretLen = 4000
	maxGroupsLen = 4000

	fieldName          = "name"
	fieldIssuer        = "issuer"
	fieldClientID      = "clientId"
	fieldClientSecret  = "clientSecret"
	fieldScopes        = "scopes"
	fieldPreset        = "preset"
	fieldSecretExpires = "secretExpiresOn"
	fieldJoinRole      = "joinRole"
	fieldJoinMode      = "joinMode"
	fieldDecision      = "decision"

	auditTargetConnection = "sso_connection"
	auditKeyReason        = "reason"
	auditKeyEmail         = "email"
)

// FieldError is a value the caller has to fix.
type FieldError struct {
	Field, Code, Message string
}

func (e *FieldError) Error() string { return e.Message }

// DraftResponse is what is being prepared.
type DraftResponse struct {
	Settings *models.SSOSettings `json:"settings"`
	// NewSecret is false when the draft keeps the client secret in use.
	NewSecret bool       `json:"newSecret"`
	TestedAt  *time.Time `json:"testedAt,omitempty"`
}

// ConnectionResponse describes a connection. The client secret is never in it.
type ConnectionResponse struct {
	UID    string `json:"uid"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
	// Settings are the ones in use, absent before the first activation.
	Settings *models.SSOSettings `json:"settings,omitempty"`
	Draft    *DraftResponse      `json:"draft,omitempty"`
	// JoinRole and JoinMode are absent for the server.
	JoinRole models.MemberRole  `json:"joinRole,omitempty"`
	JoinMode models.SSOJoinMode `json:"joinMode,omitempty"`
	// ProviderTwoFactor means that the provider asks for a second factor: its
	// sign-ins meet the two-factor requirement of the organization. Absent for
	// the server.
	ProviderTwoFactor *bool `json:"providerTwoFactor,omitempty"`
	// RedirectURI and LoginURI are the addresses to give to the provider. The
	// server has no LoginURI: a tile cannot say which organization to open.
	RedirectURI string `json:"redirectUri"`
	LoginURI    string `json:"loginUri,omitempty"`
	// Environment names what SP_OIDC_* decides, for the server only.
	Environment []string `json:"environment,omitempty"`
	// LinkedAccounts counts the accounts that have signed in with it.
	LinkedAccounts int       `json:"linkedAccounts"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// CreateConnectionRequest starts a connection.
type CreateConnectionRequest struct {
	Name string `json:"name"`
}

// DraftRequest prepares new settings. A nil or empty secret keeps the current one.
type DraftRequest struct {
	Settings     models.SSOSettings `json:"settings"`
	ClientSecret *string            `json:"clientSecret"`
}

// UpdateConnectionRequest changes what needs no test.
type UpdateConnectionRequest struct {
	Name            *string             `json:"name"`
	SecretExpiresOn *string             `json:"secretExpiresOn"`
	JoinRole        *models.MemberRole  `json:"joinRole"`
	JoinMode        *models.SSOJoinMode `json:"joinMode"`
	// ProviderTwoFactor declares that the provider asks for a second factor.
	ProviderTwoFactor *bool `json:"providerTwoFactor"`
}

func (s *Service) connectionResponse(
	ctx context.Context, connection *models.SSOConnection,
) (*ConnectionResponse, error) {
	identities, err := s.DB.ListSSOIdentities(ctx, connection.UID)
	if err != nil {
		return nil, fmt.Errorf("list the linked accounts: %w", err)
	}

	resp := &ConnectionResponse{
		UID: connection.UID, Name: connection.Name, Active: connection.Active(), Settings: connection.Settings,
		JoinRole: connection.JoinRole, JoinMode: connection.JoinMode, ProviderTwoFactor: &connection.ProviderTwoFactor,
		RedirectURI:    s.callbackURL(connection.UID),
		LoginURI:       s.Config.Server.BaseURL + auth.ConnectionLoginPath(connection.UID),
		LinkedAccounts: len(identities), CreatedAt: connection.CreatedAt, UpdatedAt: connection.UpdatedAt,
	}

	if connection.OrgUID() == "" {
		s.describeServer(connection, resp)
	}

	if connection.DraftSettings != nil {
		resp.Draft = &DraftResponse{
			Settings:  connection.DraftSettings,
			NewSecret: connection.DraftClientSecret != nil, TestedAt: connection.DraftTestedAt,
		}
	}

	return resp, nil
}

// GetConnection returns the connection of the organization, ErrNoConnection when
// it has none.
func (s *Service) GetConnection(ctx context.Context, orgSlug string) (*ConnectionResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	connection, err := s.connection(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	// A provider that only the environment or the configuration file describes
	// gets its row here, like at the first sign-in.
	if connection == nil && isServer(org) && s.serverActive() {
		if connection, err = auth.ServerConnection(ctx, s.DB, s.Config); err != nil {
			return nil, err
		}
	}

	if connection == nil {
		return nil, ErrNoConnection
	}

	return s.connectionResponse(ctx, connection)
}

// CreateConnection starts a connection nobody can sign in with. It comes before
// the settings because the provider asks for its redirect URI first.
func (s *Service) CreateConnection(
	ctx context.Context, orgSlug string, req CreateConnectionRequest,
) (*ConnectionResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	defer s.lock(org.UID)()

	existing, err := s.connection(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	if existing != nil {
		return nil, ErrConnectionExists
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = defaultName
	}

	if err = checkName(name); err != nil {
		return nil, err
	}

	connection := models.NewSSOConnection(org.UID, name)

	if isServer(org) {
		// The accounts linked before the provider was a connection come with it.
		connection, err = s.DB.EnsureServerSSOConnection(ctx, connection)
	} else {
		err = s.DB.SaveSSOConnection(ctx, connection)
	}

	if err != nil {
		return nil, fmt.Errorf("save the connection: %w", err)
	}

	return s.connectionResponse(ctx, connection)
}

// change loads the connection of the organization under its lock, lets apply
// change it, and saves it.
func (s *Service) change(
	ctx context.Context, orgSlug string,
	apply func(org *models.Organization, connection *models.SSOConnection) error,
) (*ConnectionResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	defer s.lock(org.UID)()

	connection, err := s.connection(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	if connection == nil {
		return nil, ErrNoConnection
	}

	if err = apply(org, connection); err != nil {
		return nil, err
	}

	if err = s.DB.SaveSSOConnection(ctx, connection); err != nil {
		return nil, fmt.Errorf("save the connection: %w", err)
	}

	if isServer(org) {
		s.refreshServer(ctx)
	}

	return s.connectionResponse(ctx, connection)
}

// SaveDraft prepares new settings, which nobody signs in with before a test.
func (s *Service) SaveDraft(ctx context.Context, orgSlug string, req *DraftRequest) (*ConnectionResponse, error) {
	server := orgSlug == serverScope

	sent := &req.Settings
	if server {
		sent = withEnvironment(sent)
	}

	settings, err := s.checkSettings(sent, server)
	if err != nil {
		return nil, err
	}

	secret := ""
	if req.ClientSecret != nil {
		secret = strings.TrimSpace(*req.ClientSecret)
	}

	if len(secret) > maxSecretLen {
		return nil, &FieldError{fieldClientSecret, "TOO_LONG", "this is too long for a client secret"}
	}

	// Read now rather than at the first sign-in: a typo shows next to its field.
	if _, err = s.client(server).Discover(ctx, settings.Issuer, true); err != nil {
		failure := idp.AsError(err)

		return nil, &FieldError{fieldIssuer, string(failure.Reason), issuerMessage(failure)}
	}

	return s.change(ctx, orgSlug, func(org *models.Organization, connection *models.SSOConnection) error {
		switch {
		case secret != "":
			sealed, sealErr := s.Secrets.Seal(ctx, org.UID, secret)
			if sealErr != nil {
				return sealErr
			}

			connection.DraftClientSecret = &sealed
		case connection.DraftClientSecret != nil && sameApplication(connection.DraftSettings, settings):
		case connection.ClientSecret != nil && sameApplication(connection.Settings, settings):
			connection.DraftClientSecret = nil
		case server && s.hasOutsideSecret(settings):
			connection.DraftClientSecret = nil
		default:
			// Never sent to another application than its own.
			return &FieldError{fieldClientSecret, "REQUIRED", "enter the client secret of this application"}
		}

		connection.DraftSettings, connection.DraftTestedAt = settings, nil

		return nil
	})
}

// DropDraft forgets what was being prepared.
func (s *Service) DropDraft(ctx context.Context, orgSlug string) (*ConnectionResponse, error) {
	return s.change(ctx, orgSlug, func(_ *models.Organization, connection *models.SSOConnection) error {
		connection.DraftSettings, connection.DraftClientSecret, connection.DraftTestedAt = nil, nil, nil

		return nil
	})
}

// Activate puts the tested draft in use.
func (s *Service) Activate(ctx context.Context, orgSlug string) (*ConnectionResponse, error) {
	activated, err := s.change(ctx, orgSlug, func(org *models.Organization, connection *models.SSOConnection) error {
		if connection.DraftSettings == nil {
			return ErrNoDraft
		}

		if connection.DraftTestedAt == nil {
			return ErrNotTested
		}

		// A sub belongs to one issuer, and in Entra ID to one application. The
		// accounts are linked again by address at their next sign-in.
		live := s.liveSettings(connection)

		dropLinks := live != nil && !sameApplication(live, connection.DraftSettings)
		if dropLinks {
			if err := s.DB.DeleteSSOIdentities(ctx, connection.UID, ""); err != nil {
				return fmt.Errorf("drop the links: %w", err)
			}
		}

		if connection.DraftClientSecret != nil || !sameApplication(connection.Settings, connection.DraftSettings) {
			connection.ClientSecret = connection.DraftClientSecret
		}

		connection.Settings = connection.DraftSettings

		connection.DraftSettings, connection.DraftClientSecret, connection.DraftTestedAt = nil, nil, nil
		connection.SecretRemindedAt = nil

		s.inUse.Store(nil)
		s.audit(ctx, org.UID, models.EventTypeSSOConnectionActivated, connection, models.JSONMap{
			fieldName: connection.Name, fieldIssuer: connection.Settings.Issuer,
			"client_id": connection.Settings.ClientID, "links_dropped": dropLinks,
		})

		return nil
	})
	if err == nil && orgSlug == serverScope {
		s.dropParameters(ctx)
	}

	return activated, err
}

// UpdateConnection changes what needs no test.
func (s *Service) UpdateConnection(
	ctx context.Context, orgSlug string, req *UpdateConnectionRequest,
) (*ConnectionResponse, error) {
	if orgSlug == serverScope {
		if err := checkServerUpdate(req); err != nil {
			return nil, err
		}
	}

	return s.change(ctx, orgSlug, func(org *models.Organization, connection *models.SSOConnection) error {
		changed, err := applyUpdate(connection, req)
		if err != nil {
			return err
		}

		if len(changed) > 0 {
			s.audit(ctx, org.UID, models.EventTypeSSOConnectionUpdated, connection,
				models.JSONMap{"changed": strings.Join(changed, ",")})
		}

		return nil
	})
}

func applyUpdate(connection *models.SSOConnection, req *UpdateConnectionRequest) ([]string, error) {
	var changed []string

	if req.Name != nil && strings.TrimSpace(*req.Name) != connection.Name {
		name := strings.TrimSpace(*req.Name)
		if err := checkName(name); err != nil {
			return nil, err
		}

		connection.Name = name
		changed = append(changed, fieldName)
	}

	if req.SecretExpiresOn != nil && connection.Settings != nil &&
		*req.SecretExpiresOn != connection.Settings.SecretExpiresOn {
		if err := checkDate(*req.SecretExpiresOn); err != nil {
			return nil, err
		}

		settings := *connection.Settings
		settings.SecretExpiresOn = *req.SecretExpiresOn
		connection.Settings, connection.SecretRemindedAt = &settings, nil
		changed = append(changed, fieldSecretExpires)
	}

	if req.ProviderTwoFactor != nil && *req.ProviderTwoFactor != connection.ProviderTwoFactor {
		connection.ProviderTwoFactor = *req.ProviderTwoFactor
		changed = append(changed, "providerTwoFactor")
	}

	joins, err := applyJoins(connection, req)

	return append(changed, joins...), err
}

// applyJoins changes how the people who sign in for the first time join.
func applyJoins(connection *models.SSOConnection, req *UpdateConnectionRequest) ([]string, error) {
	var changed []string

	if req.JoinRole != nil && *req.JoinRole != connection.JoinRole {
		if *req.JoinRole != models.MemberRoleUser && *req.JoinRole != models.MemberRoleViewer {
			return nil, &FieldError{fieldJoinRole, "INVALID_ROLE", "must be user or viewer"}
		}

		connection.JoinRole = *req.JoinRole
		changed = append(changed, fieldJoinRole)
	}

	if req.JoinMode != nil && *req.JoinMode != connection.JoinMode {
		if *req.JoinMode != models.SSOJoinAuto && *req.JoinMode != models.SSOJoinApproval {
			return nil, &FieldError{fieldJoinMode, "INVALID_MODE", "must be auto or approval"}
		}

		connection.JoinMode = *req.JoinMode
		changed = append(changed, fieldJoinMode)
	}

	return changed, nil
}

// DeleteConnection ends the connection. The accounts stay, and sign in with
// their other methods.
func (s *Service) DeleteConnection(ctx context.Context, orgSlug string) error {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return err
	}

	defer s.lock(org.UID)()

	connection, err := s.connection(ctx, org.UID)
	if err != nil {
		return err
	}

	if connection == nil {
		return ErrNoConnection
	}

	if err = s.checkDeletion(ctx, org); err != nil {
		return err
	}

	if err = s.DB.DeleteSSOConnection(ctx, connection.UID); err != nil {
		return fmt.Errorf("delete the connection: %w", err)
	}

	s.inUse.Store(nil)
	s.audit(ctx, org.UID, models.EventTypeSSOConnectionDeleted, connection, models.JSONMap{fieldName: connection.Name})

	if isServer(org) {
		s.dropParameters(ctx)
		s.refreshServer(ctx)
	}

	return nil
}

func (s *Service) checkDeletion(ctx context.Context, org *models.Organization) error {
	if isServer(org) {
		outside := systemconfig.OIDCOutsideConnection(s.Config)
		if outside.Configured() {
			return ErrSetByEnvironment
		}

		return nil
	}

	required, err := s.Auth.RequiresOrgConnection(ctx, org.UID)
	if err != nil {
		return err
	}

	if required {
		return ErrConnectionRequired
	}

	domains, err := s.DB.ListOrgDomains(ctx, org.UID)
	if err != nil {
		return err
	}

	if slices.ContainsFunc(domains, func(domain *models.OrgDomain) bool { return domain.ManagedAt != nil }) {
		return ErrConnectionManages
	}

	return nil
}

func (s *Service) audit(
	ctx context.Context, orgUID string, eventType models.EventType, connection *models.SSOConnection,
	payload models.JSONMap,
) {
	// The events belong to an organization, and the server has none.
	if orgUID == "" {
		slog.InfoContext(ctx, "Identity provider of the server", "event", eventType, "details", payload)

		return
	}

	audit.Record(ctx, s.DB, orgUID, eventType,
		audit.Target{Type: auditTargetConnection, UID: connection.UID, Name: connection.Name}, payload)
}

// checkSettings cleans the settings of an organization, or of the server.
func (s *Service) checkSettings(sent *models.SSOSettings, server bool) (*models.SSOSettings, error) {
	settings := &models.SSOSettings{
		Preset: strings.TrimSpace(sent.Preset), Issuer: strings.TrimSpace(sent.Issuer),
		ClientID: strings.TrimSpace(sent.ClientID), Scopes: strings.Join(strings.Fields(sent.Scopes), " "),
		EmailClaim: strings.TrimSpace(sent.EmailClaim), NameClaim: strings.TrimSpace(sent.NameClaim),
		SecretExpiresOn: strings.TrimSpace(sent.SecretExpiresOn),
	}

	// What an organization has no use for is dropped, like any unknown field.
	if server {
		settings.AvatarClaim, settings.GroupsClaim = strings.TrimSpace(sent.AvatarClaim), strings.TrimSpace(sent.GroupsClaim)
		settings.SuperAdminGroups = strings.TrimSpace(sent.SuperAdminGroups)
		settings.OrgAdminGroups = strings.TrimSpace(sent.OrgAdminGroups)
	}

	switch settings.Preset {
	case "okta", "entra", "google", "keycloak", "other":
	case "":
		settings.Preset = "other"
	default:
		return nil, &FieldError{fieldPreset, "INVALID_PRESET", "must be okta, entra, google, keycloak or other"}
	}

	if problem := checkIssuer(s.client(server), settings.Issuer, server); problem != nil {
		return nil, &FieldError{fieldIssuer, problem.code, problem.message}
	}

	if settings.ClientID == "" {
		return nil, &FieldError{fieldClientID, "REQUIRED", "enter the client ID"}
	}

	if err := checkLengths(settings); err != nil {
		return nil, err
	}

	return settings, checkDate(settings.SecretExpiresOn)
}

func checkLengths(settings *models.SSOSettings) error {
	fields := []struct {
		name, value string
		longest     int
	}{
		{fieldClientID, settings.ClientID, maxClientLen},
		{fieldScopes, settings.Scopes, maxScopesLen},
		{"emailClaim", settings.EmailClaim, maxClaimLen},
		{"nameClaim", settings.NameClaim, maxClaimLen},
		{"avatarClaim", settings.AvatarClaim, maxClaimLen},
		{"groupsClaim", settings.GroupsClaim, maxClaimLen},
		{"superAdminGroups", settings.SuperAdminGroups, maxGroupsLen},
		{"orgAdminGroups", settings.OrgAdminGroups, maxGroupsLen},
	}

	for i := range fields {
		if len(fields[i].value) > fields[i].longest {
			return &FieldError{fields[i].name, "TOO_LONG", "this is too long"}
		}
	}

	return nil
}

func checkName(name string) error {
	if name == "" || len(name) > maxNameLen {
		return &FieldError{fieldName, "INVALID_NAME", "enter a name of at most 100 characters"}
	}

	return nil
}

func checkDate(date string) error {
	if date == "" {
		return nil
	}

	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return &FieldError{fieldSecretExpires, "INVALID_DATE", "enter a date such as 2028-01-31"}
	}

	return nil
}

func issuerMessage(failure *idp.Error) string {
	message := "this address does not answer like an OpenID Connect provider"

	switch failure.Reason {
	case idp.ReasonIssuerUnreachable:
		message = "this address cannot be reached from the server"
	case idp.ReasonIssuerPrivate:
		message = "this address is on a private network, which the server does not call"
	case idp.ReasonIssuerMismatch:
		return "the provider at this address says that its issuer is " + failure.Detail
	case idp.ReasonIssuerInvalid, idp.ReasonSecretRefused, idp.ReasonCodeRefused, idp.ReasonTokenInvalid,
		idp.ReasonProviderError, idp.ReasonEmailMissing, idp.ReasonEmailNotVerified, idp.ReasonInternal:
	}

	if failure.Detail != "" {
		message += ": " + failure.Detail
	}

	return message
}

// fingerprint identifies a draft: a test only counts for the settings it used.
func fingerprint(connection *models.SSOConnection) string {
	secret := connection.ClientSecret
	if connection.DraftClientSecret != nil {
		secret = connection.DraftClientSecret
	}

	raw, _ := json.Marshal([]any{connection.DraftSettings, secret}) //nolint:errchkjson // plain strings
	sum := sha256.Sum256(raw)

	return hex.EncodeToString(sum[:])
}
