// Package installauth decides what the member who started a chat-app install
// may change in an organization. Slack, Discord and Microsoft Teams share it,
// so the three installs cannot drift apart.
package installauth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

var (
	// ErrNotAuthorized is returned when the member who started an install may
	// not complete it: they left the organization, were demoted or deleted, or
	// the organization is gone.
	ErrNotAuthorized = errors.New("install not authorized")
	// ErrAdminRequired is returned when an install names an existing
	// integration and the member is not an admin. It wraps ErrNotAuthorized.
	ErrAdminRequired = fmt.Errorf("%w: only an admin can reconnect an existing integration", ErrNotAuthorized)
)

// AdminRequiredMessage is what the API answers with ErrAdminRequired.
const AdminRequiredMessage = "Admin access required to reconnect an existing integration"

// Installer is the member an install runs for, with their current rights.
type Installer struct {
	Org  *models.Organization
	User *models.User
	// Admin is true for a super admin and for an admin or owner of Org.
	Admin bool
}

// CheckTarget returns ErrAdminRequired unless the installer may install over
// an existing integration.
func (i *Installer) CheckTarget() error {
	if !i.Admin {
		return ErrAdminRequired
	}

	return nil
}

// AuthorizeTarget checks that userUID may install over an existing integration
// of orgUID.
func AuthorizeTarget(ctx context.Context, dbService db.Service, orgUID, userUID string) error {
	installer, err := Authorize(ctx, dbService, orgUID, userUID)
	if err != nil {
		return err
	}

	return installer.CheckTarget()
}

// IsAdmin tells whether userUID is an admin of orgUID. Someone who may not
// install at all is not.
func IsAdmin(ctx context.Context, dbService db.Service, orgUID, userUID string) (bool, error) {
	err := AuthorizeTarget(ctx, dbService, orgUID, userUID)
	if errors.Is(err, ErrNotAuthorized) {
		return false, nil
	}

	return err == nil, err
}

// Authorize reads the rights of userUID in orgUID from the database. It
// returns ErrNotAuthorized below the `user` role, the one an install needs.
func Authorize(ctx context.Context, dbService db.Service, orgUID, userUID string) (*Installer, error) {
	org, err := dbService.GetOrganization(ctx, orgUID)
	if err != nil {
		return nil, lookupError(err, "organization")
	}

	return authorize(ctx, dbService, org, userUID)
}

// AuthorizeBySlug is Authorize for an organization known by its slug.
func AuthorizeBySlug(ctx context.Context, dbService db.Service, orgSlug, userUID string) (*Installer, error) {
	org, err := dbService.GetOrganizationBySlug(ctx, orgSlug)
	if err != nil {
		return nil, lookupError(err, "organization")
	}

	return authorize(ctx, dbService, org, userUID)
}

func authorize(
	ctx context.Context, dbService db.Service, org *models.Organization, userUID string,
) (*Installer, error) {
	if userUID == "" {
		return nil, fmt.Errorf("%w: no installing user", ErrNotAuthorized)
	}

	user, err := dbService.GetUser(ctx, userUID)
	if err != nil {
		return nil, lookupError(err, "installing user")
	}

	if user.SuperAdmin {
		return &Installer{Org: org, User: user, Admin: true}, nil
	}

	member, err := dbService.GetMemberByUserAndOrg(ctx, user.UID, org.UID)
	if err != nil {
		return nil, lookupError(err, "membership")
	}

	if !member.Role.AtLeast(models.MemberRoleUser) {
		return nil, fmt.Errorf("%w: role %q cannot install integrations", ErrNotAuthorized, member.Role)
	}

	return &Installer{Org: org, User: user, Admin: member.Role.AtLeast(models.MemberRoleAdmin)}, nil
}

func lookupError(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s not found", ErrNotAuthorized, what)
	}

	return fmt.Errorf("get %s: %w", what, err)
}

// RecordMove writes an integration.updated audit event when an install moved
// conn from one workspace to another. field names the setting holding the
// workspace ID (team_id, guild_id or tenant_id). Connecting an integration
// that had no workspace yet is not a move.
func RecordMove(
	ctx context.Context, dbService db.Service, conn *models.Integration, userUID, field, oldID, newID string,
) {
	if oldID == "" || oldID == newID {
		return
	}

	changed, safe := audit.Changes(map[string]any{field: oldID}, map[string]any{field: newID})

	audit.Record(audit.WithUser(ctx, userUID, models.ActorTypeUser), dbService,
		conn.OrganizationUID, models.EventTypeIntegrationUpdated,
		audit.Target{Type: "integration", UID: conn.UID, Name: conn.Name},
		audit.ChangePayload(changed, safe, nil, models.JSONMap{
			"action":           "workspace_changed",
			"integration_type": string(conn.Type),
		}))
}
