package models

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// SCIM provisioning (spec 2026-12-30-03): the identity provider of an
// organization creates and removes its members.

// SCIMUserAttributes are the names and email the identity provider sent. They
// are returned to it, and never copied to the account.
type SCIMUserAttributes struct {
	DisplayName string `json:"displayName,omitempty"`
	GivenName   string `json:"givenName,omitempty"`
	FamilyName  string `json:"familyName,omitempty"`
	Formatted   string `json:"formatted,omitempty"`
	Email       string `json:"email,omitempty"`
}

// SCIMUser is a person as the identity provider of an organization describes
// them, linked to an account. It outlives the membership: a person deactivated
// (Active false) or deleted (DeletedAt set) there cannot join the organization
// again.
type SCIMUser struct {
	bun.BaseModel `bun:"table:scim_users,alias:scim_user"`

	UID             string             `bun:"uid,pk,type:varchar(36)"`
	OrganizationUID string             `bun:"organization_uid,notnull"`
	UserUID         string             `bun:"user_uid,notnull"`
	UserName        string             `bun:"user_name,notnull"`
	ExternalID      *string            `bun:"external_id"`
	Active          bool               `bun:"active,notnull"`
	Attributes      SCIMUserAttributes `bun:"attributes,type:jsonb,notnull"`
	CreatedAt       time.Time          `bun:"created_at,notnull,default:current_timestamp"`
	UpdatedAt       time.Time          `bun:"updated_at,notnull,default:current_timestamp"`
	DeletedAt       *time.Time         `bun:"deleted_at"`
}

// NewSCIMUser builds an active SCIM user with a generated UID.
func NewSCIMUser(orgUID, userUID, userName string) *SCIMUser {
	now := time.Now()

	return &SCIMUser{
		UID:             uuid.New().String(),
		OrganizationUID: orgUID,
		UserUID:         userUID,
		UserName:        userName,
		Active:          true,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

// Deprovisioned reports whether the identity provider took the person's access
// away. A nil record means that it never managed them.
func (u *SCIMUser) Deprovisioned() bool {
	return u != nil && (!u.Active || u.DeletedAt != nil)
}

// SCIMUserAddress is an address that names a SCIM user: the userName, the email
// the identity provider sent, or the one of the linked account. It outlives the
// account, so a removed person is recognized under a new one.
type SCIMUserAddress struct {
	bun.BaseModel `bun:"table:scim_user_addresses,alias:scim_user_address"`

	SCIMUserUID     string `bun:"scim_user_uid,pk"`
	OrganizationUID string `bun:"organization_uid,notnull"`
	// Address is normalized, see NormalizeSCIMAddress.
	Address string `bun:"address,pk"`
}

// NormalizeSCIMAddress is the form two addresses are compared in to tell whether
// they reach the same person: trimmed, lower case, without the +tag of the local
// part. Dots stay: ignoring them is specific to one mail provider, and would
// confuse two people elsewhere. It returns "" for what is not an address, such
// as an opaque userName.
func NormalizeSCIMAddress(raw string) string {
	address := strings.ToLower(strings.TrimSpace(raw))

	at := strings.LastIndex(address, "@")
	if at <= 0 || at == len(address)-1 || strings.ContainsAny(address, " \t\r\n") {
		return ""
	}

	local, domain := address[:at], address[at:]
	if tag := strings.Index(local, "+"); tag > 0 {
		local = local[:tag]
	}

	return local + domain
}
