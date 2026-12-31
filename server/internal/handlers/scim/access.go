package scim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/entitlements"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
)

// refusalNoticeInterval bounds the emails about the last owner: an identity
// provider retries a refused removal for days.
const refusalNoticeInterval = 24 * time.Hour

func memberTarget(member *models.OrganizationMember, email string) audit.Target {
	return audit.Target{Type: "member", UID: member.UserUID, Name: email}
}

// giveAccess makes the person a member of the organization, unless they are one.
func (s *Service) giveAccess(ctx context.Context, org *models.Organization, user *models.User) error {
	member, err := s.db.GetMemberByUserAndOrg(ctx, user.UID, org.UID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("get the member: %w", err)
	}

	if err == nil && member != nil {
		return s.syncRole(ctx, org, user.UID)
	}

	if err = s.accounts.CheckMembershipSlot(ctx, org.UID); err != nil {
		var quota *entitlements.QuotaError
		if errors.As(err, &quota) {
			return refused("The organization already has its maximum of %d members", quota.Limit)
		}

		return err
	}

	role, err := s.teamRole(ctx, org.UID, user.UID)
	if err != nil {
		return err
	}

	if role == "" {
		role = models.MemberRoleUser
	}

	now := time.Now()
	source := models.MemberRoleSourceSCIM
	member = models.NewOrganizationMember(org.UID, user.UID, role)
	member.RoleSource = &source
	member.JoinedAt = &now

	if err = s.db.CreateOrganizationMember(ctx, member); err != nil {
		return fmt.Errorf("create the member: %w", err)
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeMemberJoined, memberTarget(member, user.Email), models.JSONMap{
		auditKeyEmail: user.Email, auditKeyRole: string(role), auditKeySource: auditSource,
	})

	return nil
}

// checkRemovable refuses to take the last owner or the last admin out of the
// organization: nobody could manage it any more. The owners get an email, since
// the identity provider only shows the refusal to its own administrator.
func (s *Service) checkRemovable(ctx context.Context, org *models.Organization, record *models.SCIMUser) error {
	member, err := s.db.GetMemberByUserAndOrg(ctx, record.UserUID, org.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("get the member: %w", err)
	}

	last := ""

	if member.Role == models.MemberRoleOwner {
		owners, countErr := s.db.CountOwnersByOrg(ctx, org.UID)
		if countErr != nil {
			return countErr
		}

		if owners <= 1 {
			last = "owner"
		}
	}

	if last == "" && member.Role.AtLeast(models.MemberRoleAdmin) {
		admins, countErr := s.db.CountAdminsByOrg(ctx, org.UID)
		if countErr != nil {
			return countErr
		}

		if admins <= 1 {
			last = "admin"
		}
	}

	if last == "" {
		return nil
	}

	s.notifyRefusal(ctx, org, record)

	return refused("%s is the last %s of the organization: give this role to somebody else in SolidPing first",
		record.UserName, last)
}

func (s *Service) notifyRefusal(ctx context.Context, org *models.Organization, record *models.SCIMUser) {
	interval := refusalNoticeInterval

	created, err := s.db.SetStateEntryIfNotExists(
		ctx, &org.UID, "scim:removal_refused:"+record.UserUID, &models.JSONMap{}, &interval)
	if err != nil {
		slog.WarnContext(ctx, "SCIM: cannot record the refusal notice", "orgUID", org.UID, "error", err)

		return
	}

	if created {
		s.accounts.NotifySCIM(ctx, org, &auth.SCIMNotice{
			Refused: true, Email: record.UserName, Name: displayName(&record.Attributes),
		})
	}
}

// takeAccess ends the membership and every credential of the person on this
// organization. It runs after the record says so (inactive or deleted), so a
// failure in the middle is finished by the next attempt and never leaves a way
// back in. Running it again changes nothing.
func (s *Service) takeAccess(ctx context.Context, org *models.Organization, record *models.SCIMUser) error {
	member, err := s.db.GetMemberByUserAndOrg(ctx, record.UserUID, org.UID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("get the member: %w", err)
	}

	isMember := err == nil && member != nil

	if isMember {
		if _, err = s.db.RemoveOrganizationMember(ctx, member.UID); err != nil {
			return fmt.Errorf("remove the member: %w", err)
		}
	}

	// Teams of the identity provider included. When leaving a group also takes
	// the application away, Okta only sends active: false, never the removal from
	// the group: a team kept here would give its role back to somebody who left
	// it. Okta sends the groups again when the person comes back.
	left, err := s.db.RemoveUserFromTeams(ctx, org.UID, record.UserUID)
	if err != nil {
		return fmt.Errorf("remove from the teams: %w", err)
	}

	email := s.accountEmail(ctx, record)

	for _, team := range left {
		s.auditMember(ctx, org.UID, team, record.UserUID, email, actionRemoved)
	}

	if err = s.accounts.RevokeOrgTokens(ctx, org.UID, record.UserUID); err != nil {
		return fmt.Errorf("revoke the tokens: %w", err)
	}

	if !isMember {
		return nil
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeMemberRemoved, memberTarget(member, email), models.JSONMap{
		auditKeyEmail: email, auditKeyRole: string(member.Role), auditKeySource: auditSource,
	})

	schedules, policies := s.stillPaged(ctx, org.UID, record.UserUID)
	if len(schedules)+len(policies) > 0 {
		s.accounts.NotifySCIM(ctx, org, &auth.SCIMNotice{
			Email: email, Name: displayName(&record.Attributes), Schedules: schedules, Policies: policies,
		})
	}

	return nil
}

// accountEmail is the address of the linked account, which the identity provider
// may know under another one.
func (s *Service) accountEmail(ctx context.Context, record *models.SCIMUser) string {
	if user, err := s.db.GetUser(ctx, record.UserUID); err == nil {
		return user.Email
	}

	return record.UserName
}

// stillPaged names the on-call schedules and escalation policies that still
// count on the person. Best effort: it only feeds an email.
func (s *Service) stillPaged(ctx context.Context, orgUID, userUID string) ([]string, []string) {
	schedules, err := s.schedulesOf(ctx, orgUID, userUID)
	if err != nil {
		slog.WarnContext(ctx, "SCIM: cannot list the on-call schedules", "orgUID", orgUID, "error", err)
	}

	policies, err := s.policiesOf(ctx, orgUID, userUID)
	if err != nil {
		slog.WarnContext(ctx, "SCIM: cannot list the escalation policies", "orgUID", orgUID, "error", err)
	}

	return schedules, policies
}

func (s *Service) schedulesOf(ctx context.Context, orgUID, userUID string) ([]string, error) {
	schedules, err := s.db.ListOnCallSchedules(ctx, orgUID)
	if err != nil {
		return nil, err
	}

	var names []string

	now := time.Now()

	for _, schedule := range schedules {
		users, listErr := s.db.ListOnCallScheduleUsers(ctx, schedule.UID)
		if listErr != nil {
			return names, listErr
		}

		found := false
		for _, user := range users {
			found = found || user.UserUID == userUID
		}

		if !found {
			overrides, overridesErr := s.db.ListOnCallScheduleOverrides(ctx, schedule.UID, &now, nil)
			if overridesErr != nil {
				return names, overridesErr
			}

			for _, override := range overrides {
				found = found || override.UserUID == userUID
			}
		}

		if found {
			names = append(names, schedule.Name)
		}
	}

	return names, nil
}

func (s *Service) policiesOf(ctx context.Context, orgUID, userUID string) ([]string, error) {
	policies, err := s.db.ListEscalationPolicies(ctx, orgUID)
	if err != nil {
		return nil, err
	}

	var names []string

	for _, policy := range policies {
		steps, stepsErr := s.db.ListEscalationPolicySteps(ctx, policy.UID)
		if stepsErr != nil {
			return names, stepsErr
		}

		if len(steps) == 0 {
			continue
		}

		stepUIDs := make([]string, 0, len(steps))
		for _, step := range steps {
			stepUIDs = append(stepUIDs, step.UID)
		}

		targets, targetsErr := s.db.ListEscalationPolicyTargets(ctx, stepUIDs)
		if targetsErr != nil {
			return names, targetsErr
		}

		for _, target := range targets {
			if target.TargetType == models.EscalationTargetUser && target.TargetUID != nil && *target.TargetUID == userUID {
				names = append(names, policy.Name)

				break
			}
		}
	}

	return names, nil
}

// teamRole is the highest role the SCIM teams of the person give, empty when
// they give none.
func (s *Service) teamRole(ctx context.Context, orgUID, userUID string) (models.MemberRole, error) {
	roles, err := s.db.SCIMRolesOfMember(ctx, orgUID, userUID)
	if err != nil {
		return "", fmt.Errorf("list the roles of the teams: %w", err)
	}

	highest := models.MemberRole("")

	for _, role := range roles {
		if highest == "" || role.AtLeast(highest) {
			highest = role
		}
	}

	return highest, nil
}

// SyncRoles recomputes the organization role of these users.
func (s *Service) SyncRoles(ctx context.Context, org *models.Organization, userUIDs []string) error {
	for _, userUID := range userUIDs {
		if err := s.syncRole(ctx, org, userUID); err != nil {
			return err
		}
	}

	return nil
}

// syncRole gives a member the role of their SCIM teams. A role given by hand is
// raised, never lowered, and an owner is never touched.
func (s *Service) syncRole(ctx context.Context, org *models.Organization, userUID string) error {
	member, err := s.db.GetMemberByUserAndOrg(ctx, userUID, org.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("get the member: %w", err)
	}

	if member.Role == models.MemberRoleOwner {
		return nil
	}

	wanted, err := s.teamRole(ctx, org.UID, userUID)
	if err != nil {
		return err
	}

	role := roleFor(member, wanted)
	if role == member.Role {
		return nil
	}

	if keep, keepErr := s.isLastAdmin(ctx, org.UID, member, role); keep || keepErr != nil {
		return keepErr
	}

	source := models.MemberRoleSourceSCIM

	if err = s.db.UpdateOrganizationMember(ctx, member.UID, models.OrganizationMemberUpdate{
		Role: &role, RoleSource: &source,
	}); err != nil {
		return fmt.Errorf("change the role: %w", err)
	}

	email := ""
	if user, userErr := s.db.GetUser(ctx, userUID); userErr == nil {
		email = user.Email
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeMemberRoleChanged, memberTarget(member, email), models.JSONMap{
		auditKeyEmail: email, "previous_role": string(member.Role), auditKeyRole: string(role),
		auditKeySource: auditSource,
	})

	return nil
}

// roleFor is the role a member should have when their teams give wanted.
func roleFor(member *models.OrganizationMember, wanted models.MemberRole) models.MemberRole {
	managed := member.RoleSource != nil && *member.RoleSource == models.MemberRoleSourceSCIM

	switch {
	case managed && wanted == "":
		return models.MemberRoleUser
	case !managed && (wanted == "" || member.Role.AtLeast(wanted)):
		return member.Role
	default:
		return wanted
	}
}

// isLastAdmin reports whether this role would leave the organization without an
// admin: the member then keeps the one they have.
func (s *Service) isLastAdmin(
	ctx context.Context, orgUID string, member *models.OrganizationMember, role models.MemberRole,
) (bool, error) {
	if !member.Role.AtLeast(models.MemberRoleAdmin) || role.AtLeast(models.MemberRoleAdmin) {
		return false, nil
	}

	admins, err := s.db.CountAdminsByOrg(ctx, orgUID)
	if err != nil || admins > 1 {
		return false, err
	}

	slog.WarnContext(ctx, "SCIM: keeping the role of the last admin of the organization",
		"orgUID", orgUID, "userUID", member.UserUID)

	return true, nil
}
