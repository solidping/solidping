package models

import (
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// SCIM provisioning (spec 2026-12-30-03): the identity provider of an
// organization creates and removes its members.

// SCIMConnection is the SCIM connection of an organization, one at most.
type SCIMConnection struct {
	bun.BaseModel `bun:"table:scim_connections,alias:scim_connection"`

	OrganizationUID string     `bun:"organization_uid,pk,type:varchar(36)"`
	TokenHash       string     `bun:"token_hash,notnull"`
	CreatedByUID    *string    `bun:"created_by_uid"`
	CreatedAt       time.Time  `bun:"created_at,notnull,default:current_timestamp"`
	UpdatedAt       time.Time  `bun:"updated_at,notnull,default:current_timestamp"`
	LastUsedAt      *time.Time `bun:"last_used_at"`
}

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
