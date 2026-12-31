// Package escalationtarget holds the one rule saying which escalation policy
// targets an organization may use. The policy API applies it when a policy is
// saved, the escalation step job again when it pages: a policy stored before
// the rule, or a member who left since, must not reach outside the organization.
package escalationtarget

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

var (
	// ErrNotInOrganization covers a target that does not exist and one of
	// another organization alike, so the answer never says that a UID exists
	// somewhere else.
	ErrNotInOrganization = errors.New("target not found in this organization")
	// ErrServiceAccount refuses a member nobody is behind (an AI agent, an
	// identity provider): it is no one to page (spec 2026-12-11-12).
	ErrServiceAccount = errors.New("a service account cannot be an escalation target")
)

// Check returns nil when orgUID may page the target: a current member who is
// not a service account, or a live schedule or channel of the organization.
// An error other than the two above is a failed lookup.
func Check(
	ctx context.Context, dbSvc db.Service, orgUID string, targetType models.EscalationTargetType, uid string,
) error {
	if targetType == models.EscalationTargetAllAdmins {
		return nil
	}

	// The columns are uuid-typed on Postgres, where anything else is a query error.
	if _, err := uuid.Parse(uid); err != nil {
		return ErrNotInOrganization
	}

	var err error

	switch targetType {
	case models.EscalationTargetUser:
		err = checkUser(ctx, dbSvc, orgUID, uid)
	case models.EscalationTargetSchedule:
		_, err = dbSvc.GetOnCallSchedule(ctx, orgUID, uid)
	case models.EscalationTargetConnection:
		var channel *models.Integration

		channel, err = dbSvc.GetChannel(ctx, uid)
		if err == nil && channel.OrganizationUID != orgUID {
			err = sql.ErrNoRows // answered exactly like a missing one
		}
	case models.EscalationTargetAllAdmins:
		// Names nobody: answered above.
	}

	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotInOrganization
	}

	if err != nil {
		return fmt.Errorf("check %s target: %w", targetType, err)
	}

	return nil
}

// checkUser looks the membership up first: a service account of another
// organization is answered like any other stranger.
func checkUser(ctx context.Context, dbSvc db.Service, orgUID, userUID string) error {
	if _, err := dbSvc.GetMemberByUserAndOrg(ctx, userUID, orgUID); err != nil {
		return err
	}

	user, err := dbSvc.GetUser(ctx, userUID)
	if err != nil {
		return err
	}

	if user.IsServiceAccount() {
		return ErrServiceAccount
	}

	return nil
}
