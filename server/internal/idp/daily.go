package idp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/defaults"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/i18n/recipient"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
)

const (
	day = 24 * time.Hour

	// WarnAfter is how long the record of a verified domain can be gone before
	// the owners get an email.
	WarnAfter = 3 * day
	// ReleaseAfter is how long it can be gone before the domain is lost.
	ReleaseAfter = 14 * day

	// settingsPath is the "Identity provider" page of the dashboard.
	settingsPath = "/organization/identity-provider"
	// serverSettingsPath is the "Authentication" page of the server settings.
	serverSettingsPath = "/server/auth"
)

// secretReminderDays are the reminders sent before the client secret expires.
var secretReminderDays = []int{1, 7, 30} //nolint:gochecknoglobals // constant list

// Upkeep checks the verified domains again and announces the client secrets
// that are about to expire, once a day.
type Upkeep struct {
	DB       db.Service
	Jobs     jobsvc.Service
	Resolver *Resolver
	BaseURL  string
	Logger   *slog.Logger
	Now      func() time.Time
}

// Run does the upkeep of every organization. The failure of one domain never
// stops the others.
func (u *Upkeep) Run(ctx context.Context) error {
	domains, err := u.DB.ListVerifiedOrgDomains(ctx)
	if err != nil {
		return fmt.Errorf("list the verified domains: %w", err)
	}

	for _, domain := range domains {
		if domainErr := u.recheck(ctx, domain); domainErr != nil {
			u.Logger.WarnContext(ctx, "Failed to check a verified domain again",
				"domain", domain.Domain, "organization_uid", domain.OrganizationUID, "error", domainErr)
		}
	}

	connections, err := u.DB.ListActiveSSOConnections(ctx)
	if err != nil {
		return fmt.Errorf("list the connections: %w", err)
	}

	for _, connection := range connections {
		if connectionErr := u.remindSecret(ctx, connection); connectionErr != nil {
			u.Logger.WarnContext(ctx, "Failed to announce the end of a client secret",
				"organization_uid", connection.OrganizationUID, "error", connectionErr)
		}
	}

	return nil
}

// RecordCheck stores the outcome of a lookup on the domain. A DNS that does not
// answer proves nothing: it neither starts nor ends the failure.
func RecordCheck(domain *models.OrgDomain, result models.OrgDomainCheck, now time.Time) {
	domain.LastCheckedAt, domain.LastCheckResult = &now, &result

	switch result {
	case models.OrgDomainFound:
		domain.FailingSince, domain.WarnedAt = nil, nil
	case models.OrgDomainMissing, models.OrgDomainMismatch:
		if domain.VerifiedAt != nil && domain.FailingSince == nil {
			domain.FailingSince = &now
		}
	case models.OrgDomainError:
	}
}

func (u *Upkeep) recheck(ctx context.Context, listed *models.OrgDomain) error {
	now := u.Now()
	values, lookupErr := u.Resolver.Lookup(ctx, listed.Domain)

	// Read again: the domain may have been removed during the lookup, and
	// saving the listed row would bring it back.
	domain, err := u.DB.GetOrgDomain(ctx, listed.OrganizationUID, listed.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return err
	}

	result := Compare(values, lookupErr, domain.Token)
	RecordCheck(domain, result, now)

	failing := domain.FailingSince != nil && result != models.OrgDomainError
	warn := failing && domain.WarnedAt == nil && now.Sub(*domain.FailingSince) >= WarnAfter
	// Never released without a warning first, however long the job did not run.
	release := failing && domain.WarnedAt != nil && now.Sub(*domain.WarnedAt) >= ReleaseAfter-WarnAfter

	if warn {
		domain.WarnedAt = &now
	}

	wasManaged := domain.ManagedAt != nil

	if release {
		domain.Release()
	}

	if err = u.DB.SaveOrgDomain(ctx, domain); err != nil {
		return err
	}

	switch {
	case release:
		return AnnounceLost(ctx, u.notifier(), domain, wasManaged, LostRecordGone)
	case warn:
		return u.notifier().domainNotice(ctx, domain, false, now.Add(ReleaseAfter-WarnAfter))
	default:
		return nil
	}
}

func (u *Upkeep) remindSecret(ctx context.Context, connection *models.SSOConnection) error {
	if connection.Settings == nil || connection.Settings.SecretExpiresOn == "" {
		return nil
	}

	expiry, err := time.Parse(time.DateOnly, connection.Settings.SecretExpiresOn)
	if err != nil {
		return err
	}

	now := u.Now()
	if !reminderDue(expiry, connection.SecretRemindedAt, now) {
		return nil
	}

	connection.SecretRemindedAt = &now
	if err = u.DB.SaveSSOConnection(ctx, connection); err != nil {
		return err
	}

	return u.notifier().secretNotice(ctx, connection, expiry)
}

// reminderDue reports whether a reminder was reached since the last one. There
// is none left once the secret has expired.
func reminderDue(expiry time.Time, last *time.Time, now time.Time) bool {
	if !now.Before(expiry) {
		return false
	}

	for _, days := range secretReminderDays {
		due := expiry.AddDate(0, 0, -days)
		if now.Before(due) {
			continue
		}

		return last == nil || last.Before(due)
	}

	return false
}

func (u *Upkeep) notifier() *Notifier {
	return &Notifier{DB: u.DB, Jobs: u.Jobs, BaseURL: u.BaseURL, Logger: u.Logger}
}

// Notifier writes to the people in charge of an identity provider.
type Notifier struct {
	DB      db.Service
	Jobs    jobsvc.Service
	BaseURL string
	Logger  *slog.Logger
}

// Why a domain is lost, as recorded in the audit log.
const (
	LostRecordGone = "record_gone"
	LostTakenOver  = "proved_by_another_organization"
)

// AnnounceLost records that an organization lost a domain and tells its owners.
func AnnounceLost(
	ctx context.Context, notifier *Notifier, domain *models.OrgDomain, wasManaged bool, reason string,
) error {
	event := models.NewEvent(domain.OrganizationUID, models.EventTypeOrgDomainLost, models.ActorTypeSystem)
	event.Payload = models.JSONMap{
		"target_type": "org_domain", "target_uid": domain.UID, "target_name": domain.Domain,
		"domain": domain.Domain, "managed": wasManaged, "reason": reason,
	}

	if err := notifier.DB.CreateEvent(ctx, event); err != nil {
		return fmt.Errorf("record the lost domain: %w", err)
	}

	return notifier.domainNotice(ctx, domain, true, time.Time{})
}

// domainNotice says that the record of a domain is gone (the domain is lost on
// deadline), or that the domain is lost.
func (n *Notifier) domainNotice(ctx context.Context, domain *models.OrgDomain, lost bool, deadline time.Time) error {
	data := DomainEmailData(domain.Domain, domain.Token, lost, deadline)

	return n.toOwners(ctx, domain.OrganizationUID, email.TemplateOrgDomain, data)
}

// DomainEmailData is the view model of org-domain.html, without the branding
// and the link. The email preview builds its fixture through it.
func DomainEmailData(domain, token string, lost bool, deadline time.Time) map[string]any {
	return map[string]any{
		"Domain":      domain,
		"Lost":        lost,
		"RecordName":  RecordName(domain),
		"RecordValue": token,
		"Deadline":    deadline.UTC().Format(time.RFC3339),
	}
}

// secretNotice says that the client secret is about to expire.
func (n *Notifier) secretNotice(
	ctx context.Context, connection *models.SSOConnection, expiry time.Time,
) error {
	data := SecretEmailData(connection.Name, expiry)

	if connection.OrganizationUID == nil {
		return n.toSuperAdmins(ctx, email.TemplateSSOSecret, data)
	}

	return n.toOwners(ctx, *connection.OrganizationUID, email.TemplateSSOSecret, data)
}

// SecretEmailData is the view model of sso-secret.html, without the
// branding and the link.
func SecretEmailData(provider string, expiry time.Time) map[string]any {
	return map[string]any{
		"Provider":  provider,
		"ExpiresOn": expiry.UTC().Format(time.RFC3339),
	}
}

func (n *Notifier) toOwners(ctx context.Context, orgUID, template string, data map[string]any) error {
	org, err := n.DB.GetOrganization(ctx, orgUID)
	if err != nil {
		return fmt.Errorf("get the organization: %w", err)
	}

	members, err := n.DB.ListMembersByOrg(ctx, orgUID)
	if err != nil {
		return fmt.Errorf("list the owners: %w", err)
	}

	data["SettingsURL"] = n.BaseURL + config.DashboardBasePath + "/orgs/" + org.Slug + settingsPath
	email.ApplyOrgBranding(data, org.Name, org.Slug, org.LogoURL)

	owners := make([]*models.User, 0, 1)

	for _, member := range members {
		if member.Role.AtLeast(models.MemberRoleOwner) && member.User != nil {
			owners = append(owners, member.User)
		}
	}

	return n.send(ctx, orgUID, owners, template, data)
}

// toSuperAdmins writes to the people who manage the provider of the server.
func (n *Notifier) toSuperAdmins(ctx context.Context, template string, data map[string]any) error {
	admins, err := n.DB.ListSuperAdmins(ctx)
	if err != nil {
		return fmt.Errorf("list the super admins: %w", err)
	}

	data["SettingsURL"] = n.BaseURL + config.DashboardBasePath + "/orgs/" + defaults.Organization + serverSettingsPath

	return n.send(ctx, "", admins, template, data)
}

func (n *Notifier) send(
	ctx context.Context, orgUID string, users []*models.User, template string, data map[string]any,
) error {
	if n.Jobs == nil {
		return nil
	}

	for _, user := range users {
		if !email.CanReceive(ctx, n.Logger, user.Email, "template", template, "organization_uid", orgUID) {
			continue
		}

		loc := recipient.ForUser(user)

		raw, marshalErr := json.Marshal(emailJobConfig{
			To: []string{user.Email}, Template: template, TemplateData: data,
			Locale: loc.Lang(), Timezone: loc.Timezone(),
		})
		if marshalErr != nil {
			return marshalErr
		}

		if _, err := n.Jobs.CreateJob(ctx, orgUID, string(jobdef.JobTypeEmail), raw, nil); err != nil {
			return fmt.Errorf("queue the email: %w", err)
		}
	}

	return nil
}

// emailJobConfig is the part of jobtypes.EmailJobConfig written here: jobtypes
// imports this package.
type emailJobConfig struct {
	To           []string       `json:"to"`
	Template     string         `json:"template"`
	TemplateData map[string]any `json:"templateData"`
	Locale       string         `json:"locale,omitempty"`
	Timezone     string         `json:"timezone,omitempty"`
}
