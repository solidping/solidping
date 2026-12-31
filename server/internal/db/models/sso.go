package models

import (
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// Single sign-on with OpenID Connect (spec 2026-12-31-01): the mail domains the
// organizations proved they own, the connections of the organizations and of
// the server, and the accounts linked to the people of those providers.

// OrgDomainCheck is the outcome of a lookup of the TXT record of a domain.
type OrgDomainCheck string

const (
	// OrgDomainFound means that the record holds the expected value.
	OrgDomainFound OrgDomainCheck = "found"
	// OrgDomainMissing means that there is no record.
	OrgDomainMissing OrgDomainCheck = "missing"
	// OrgDomainMismatch means that the record holds something else.
	OrgDomainMismatch OrgDomainCheck = "mismatch"
	// OrgDomainError means that the DNS did not answer.
	OrgDomainError OrgDomainCheck = "error"
)

// OrgDomain is a mail domain an organization proves it owns with a TXT record.
type OrgDomain struct {
	bun.BaseModel `bun:"table:org_domains,alias:org_domain"`

	UID             string `bun:"uid,pk,type:varchar(36)"`
	OrganizationUID string `bun:"organization_uid,notnull"`
	// Domain is in lower case and in punycode.
	Domain string `bun:"domain,notnull"`
	// Token is the whole value expected in the record.
	Token           string          `bun:"token,notnull"`
	VerifiedAt      *time.Time      `bun:"verified_at"`
	ManagedAt       *time.Time      `bun:"managed_at"`
	LastCheckedAt   *time.Time      `bun:"last_checked_at"`
	LastCheckResult *OrgDomainCheck `bun:"last_check_result"`
	FailingSince    *time.Time      `bun:"failing_since"`
	WarnedAt        *time.Time      `bun:"warned_at"`
	CreatedAt       time.Time       `bun:"created_at,notnull,default:current_timestamp"`
	UpdatedAt       time.Time       `bun:"updated_at,notnull,default:current_timestamp"`
}

// NewOrgDomain builds a domain that is not verified yet.
func NewOrgDomain(orgUID, domain, token string) *OrgDomain {
	now := time.Now()

	return &OrgDomain{
		UID: uuid.New().String(), OrganizationUID: orgUID, Domain: domain, Token: token,
		CreatedAt: now, UpdatedAt: now,
	}
}

// Release takes the domain back from the organization: neither verified nor managed.
func (d *OrgDomain) Release() {
	d.VerifiedAt, d.ManagedAt, d.FailingSince, d.WarnedAt = nil, nil, nil, nil
}

// SSOSettings are the settings of a connection, without its secret.
type SSOSettings struct {
	// Preset is the provider picked in the dashboard: okta, entra, google, keycloak or other.
	Preset   string `json:"preset"`
	Issuer   string `json:"issuer"`
	ClientID string `json:"clientId"`
	// Scopes is space-separated.
	Scopes     string `json:"scopes,omitempty"`
	EmailClaim string `json:"emailClaim,omitempty"`
	NameClaim  string `json:"nameClaim,omitempty"`
	// SecretExpiresOn is a date, 2027-01-31. Empty when the secret does not expire.
	SecretExpiresOn string `json:"secretExpiresOn,omitempty"`

	// The provider of the server only: the picture of the new accounts, and the
	// groups that make somebody a super admin, or an admin of the organization
	// they sign in to. Both lists are comma-separated.
	AvatarClaim      string `json:"avatarClaim,omitempty"`
	GroupsClaim      string `json:"groupsClaim,omitempty"`
	SuperAdminGroups string `json:"superAdminGroups,omitempty"`
	OrgAdminGroups   string `json:"orgAdminGroups,omitempty"`
}

// SSOJoinMode is what the first sign-in of a person of the domain does.
type SSOJoinMode string

const (
	// SSOJoinAuto makes them a member at once.
	SSOJoinAuto SSOJoinMode = "auto"
	// SSOJoinApproval asks an admin.
	SSOJoinApproval SSOJoinMode = "approval"
)

// SSOConnection is an OpenID Connect provider: of an organization, or of the
// whole server. What is being prepared (Draft*) replaces the live settings
// after a test sign-in.
type SSOConnection struct {
	bun.BaseModel `bun:"table:sso_connections,alias:sso_connection"`

	UID string `bun:"uid,pk,type:varchar(36)"`
	// OrganizationUID is nil for the provider of the server, which signs in any
	// account. The provider of an organization only signs in the accounts of
	// its verified domains.
	OrganizationUID *string `bun:"organization_uid"`
	Name            string  `bun:"name,notnull"`
	// Settings and ClientSecret are what people sign in with. Nil until the
	// first activation.
	Settings     *SSOSettings `bun:"settings,type:jsonb"`
	ClientSecret *string      `bun:"client_secret"`
	// DraftSettings and DraftClientSecret are being prepared. A nil secret keeps the live one.
	DraftSettings     *SSOSettings `bun:"draft_settings,type:jsonb"`
	DraftClientSecret *string      `bun:"draft_client_secret"`
	DraftTestedAt     *time.Time   `bun:"draft_tested_at"`
	SecretRemindedAt  *time.Time   `bun:"secret_reminded_at"`
	JoinRole          MemberRole   `bun:"join_role,notnull"`
	JoinMode          SSOJoinMode  `bun:"join_mode,notnull"`
	// ProviderTwoFactor is an owner declaring that the provider asks for a
	// second factor: its sign-ins then meet the two-factor requirement of the
	// organization.
	ProviderTwoFactor bool      `bun:"provider_two_factor,notnull"`
	CreatedAt         time.Time `bun:"created_at,notnull,default:current_timestamp"`
	UpdatedAt         time.Time `bun:"updated_at,notnull,default:current_timestamp"`
}

// NewSSOConnection builds a connection nobody can sign in with yet. An empty
// orgUID makes the one of the server.
func NewSSOConnection(orgUID, name string) *SSOConnection {
	now := time.Now()

	connection := &SSOConnection{
		UID: uuid.New().String(), Name: name,
		JoinRole: MemberRoleUser, JoinMode: SSOJoinAuto,
		CreatedAt: now, UpdatedAt: now,
	}

	if orgUID != "" {
		connection.OrganizationUID = &orgUID
	}

	return connection
}

// OrgUID returns the organization of the connection, "" for the server.
func (c *SSOConnection) OrgUID() string {
	if c.OrganizationUID == nil {
		return ""
	}

	return *c.OrganizationUID
}

// Active reports whether people can sign in with the connection.
func (c *SSOConnection) Active() bool {
	return c != nil && c.Settings != nil && c.ClientSecret != nil
}

// SSOIdentity links an account to a person of a provider.
type SSOIdentity struct {
	bun.BaseModel `bun:"table:sso_identities,alias:sso_identity"`

	UID           string `bun:"uid,pk,type:varchar(36)"`
	ConnectionUID string `bun:"connection_uid,notnull"`
	UserUID       string `bun:"user_uid,notnull"`
	// Subject is the sub claim, unique at one issuer only.
	Subject string `bun:"subject,notnull"`
	Email   string `bun:"email,notnull"`
	// ConfirmedAt is when the holder of the account confirmed the link. Only
	// such a link opens an account outside the domains of the organization.
	ConfirmedAt  *time.Time `bun:"confirmed_at"`
	LastSignInAt time.Time  `bun:"last_sign_in_at,notnull"`
	CreatedAt    time.Time  `bun:"created_at,notnull,default:current_timestamp"`
	UpdatedAt    time.Time  `bun:"updated_at,notnull,default:current_timestamp"`

	// Connection is only filled by ListSSOIdentitiesByUsers, without its
	// settings nor its secret.
	Connection *SSOConnection `bun:"rel:belongs-to,join:connection_uid=uid"`
}

// SignInMethodOrgOIDC is a sign-in with the identity provider of an
// organization. The one of the server is ProviderTypeOIDC.
const SignInMethodOrgOIDC = "org_oidc"

// SignInMethod names how the link signs in, like the method of a session.
func (i *SSOIdentity) SignInMethod() string {
	if i.Connection != nil && i.Connection.OrganizationUID == nil {
		return string(ProviderTypeOIDC)
	}

	return SignInMethodOrgOIDC
}

// NewSSOIdentity builds the link made by a first sign-in.
func NewSSOIdentity(connectionUID, userUID, subject, email string) *SSOIdentity {
	now := time.Now()

	return &SSOIdentity{
		UID: uuid.New().String(), ConnectionUID: connectionUID, UserUID: userUID,
		Subject: subject, Email: email, LastSignInAt: now, CreatedAt: now, UpdatedAt: now,
	}
}

// SSORefusal is a refused sign-in, kept for whoever manages the connection.
type SSORefusal struct {
	bun.BaseModel `bun:"table:sso_refusals,alias:sso_refusal"`

	UID           string `bun:"uid,pk,type:varchar(36)"`
	ConnectionUID string `bun:"connection_uid,notnull"`
	// Reference is the code the person was shown.
	Reference string    `bun:"reference,notnull"`
	Reason    string    `bun:"reason,notnull"`
	Email     *string   `bun:"email"`
	Detail    *string   `bun:"detail"`
	CreatedAt time.Time `bun:"created_at,notnull,default:current_timestamp"`
}

// NewSSORefusal builds a refusal; an empty email or detail is stored as NULL.
func NewSSORefusal(connectionUID, reference, reason, email, detail string) *SSORefusal {
	refusal := &SSORefusal{
		UID: uuid.New().String(), ConnectionUID: connectionUID,
		Reference: reference, Reason: reason, CreatedAt: time.Now(),
	}

	if email != "" {
		refusal.Email = &email
	}

	if detail != "" {
		refusal.Detail = &detail
	}

	return refusal
}
