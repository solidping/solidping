package integrations

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/slugs"
)

// Alert sources (spec 2027-01-02-02): the integration another tool posts its
// alerts to. The server owns the token, and the slug is part of the address.

const (
	// SettingsKeyAlertToken holds the token of an alert source, sealed at rest.
	SettingsKeyAlertToken = "token"

	alertTokenPrefix       = "spa_"
	alertTokenBytes        = 32
	alertSourceSlug        = "alerts"
	alertSlugClaimAttempts = 5
)

// ErrSlugConflict is returned when another integration of the organization
// already has the slug.
var ErrSlugConflict = errors.New("another integration already has this slug")

// AlertSourceCloser closes the open incidents of an alert source that was
// deleted or disabled. incidents.Service implements it.
type AlertSourceCloser interface {
	ResolveOnAlertSourceRemoved(ctx context.Context, source *models.Integration) error
}

// SetAlertSourceCloser wires the closing of the incidents of a removed source.
func (s *Service) SetAlertSourceCloser(closer AlertSourceCloser) {
	s.alertSourceCloser = closer
}

// closeAlertSourceIncidents runs after the source is stored as disabled, so an
// alert handled at the same time is closed here or by the alert itself.
func (s *Service) closeAlertSourceIncidents(ctx context.Context, conn *models.Integration) error {
	if conn.Type != models.ConnectionTypeAlerts || s.alertSourceCloser == nil {
		return nil
	}

	if err := s.alertSourceCloser.ResolveOnAlertSourceRemoved(ctx, conn); err != nil {
		return fmt.Errorf("close the incidents of the alert source: %w", err)
	}

	return nil
}

// retireAlertSource closes the incidents of an alert source about to be deleted.
// It disables the source first: an alert handled at the same time sees it and
// closes what it opened. When the closing fails the source is still there,
// disabled, and the deletion can be tried again.
func (s *Service) retireAlertSource(ctx context.Context, conn *models.Integration) error {
	if conn.Type != models.ConnectionTypeAlerts {
		return nil
	}

	if conn.Enabled {
		before := auditSnapshot(conn)
		conn.Enabled = false

		if err := s.db.UpdateChannel(ctx, conn.UID, &models.IntegrationUpdate{Enabled: &conn.Enabled}); err != nil {
			return fmt.Errorf("disable the alert source: %w", err)
		}

		changed, safe := audit.Changes(before, auditSnapshot(conn))
		audit.Record(ctx, s.db, conn.OrganizationUID, models.EventTypeIntegrationUpdated, auditTarget(conn),
			audit.ChangePayload(changed, safe, nil, models.JSONMap{auditKeyIntegrationType: string(conn.Type)}))
	}

	return s.closeAlertSourceIncidents(ctx, conn)
}

// generateAlertToken returns a fresh token: spa_ and 32 random bytes in hex.
func generateAlertToken() string {
	buf := make([]byte, alertTokenBytes)
	_, _ = rand.Read(buf) // crypto/rand.Read never fails: it crashes the program instead.

	return alertTokenPrefix + hex.EncodeToString(buf)
}

// prepareAlertSourceCreateSettings gives a new alert source its token. One sent
// by the client is ignored.
func prepareAlertSourceCreateSettings(settings models.JSONMap) models.JSONMap {
	out := make(models.JSONMap, len(settings)+1)
	for key, value := range settings {
		out[key] = value
	}

	out[SettingsKeyAlertToken] = generateAlertToken()

	return out
}

// validateAlertSourcePolicy checks the optional escalation policy of an alert
// source, and removes an empty one from settings. A policy the source already
// had (stored) is accepted even when it was deleted since: the incidents then
// use the organization's. A no-op for the other types.
func (s *Service) validateAlertSourcePolicy(
	ctx context.Context, connType models.ConnectionType, orgUID string, settings, stored map[string]any,
) error {
	const key = models.SettingsKeyEscalationPolicyUID

	raw, present := settings[key]
	if connType != models.ConnectionTypeAlerts || !present {
		return nil
	}

	if raw == nil || raw == "" {
		delete(settings, key)

		return nil
	}

	policyUID, isString := raw.(string)
	if isString && policyUID == stored[key] {
		return nil
	}

	if _, err := uuid.Parse(policyUID); err != nil {
		return fmt.Errorf("%w: %s must be the UID of an escalation policy", ErrInvalidSettings, key)
	}

	if _, err := s.db.GetEscalationPolicy(ctx, orgUID, policyUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: the organization has no such escalation policy", ErrInvalidSettings)
		}

		return err
	}

	return nil
}

// validateAlertSourceSlug checks a slug the caller typed for an alert source:
// it is a segment of the address, and must not read as a UID.
func validateAlertSourceSlug(connType models.ConnectionType, slug *string) error {
	if connType != models.ConnectionTypeAlerts || slug == nil {
		return nil
	}

	if _, err := uuid.Parse(*slug); err == nil || !slugs.Entity().Valid(*slug) {
		return fmt.Errorf("%w: the slug must be 3 to 100 lowercase letters, digits or hyphens, "+
			"starting with a letter", ErrInvalidSettings)
	}

	return nil
}

// createChannel stores a new integration. An alert source without a slug gets
// one made from its name, with a number when it is taken.
func (s *Service) createChannel(ctx context.Context, conn *models.Integration) error {
	if conn.Type != models.ConnectionTypeAlerts || conn.Slug != nil {
		err := s.db.CreateChannel(ctx, conn)
		if conn.Slug != nil && db.IsUniqueViolation(err) {
			return ErrSlugConflict
		}

		return err
	}

	var err error

	// The loop is for two sources of the same name created at the same time.
	for range alertSlugClaimAttempts {
		slug, slugErr := s.freeAlertSlug(ctx, conn.OrganizationUID, conn.Name)
		if slugErr != nil {
			return slugErr
		}

		conn.Slug = &slug

		if err = s.db.CreateChannel(ctx, conn); !db.IsUniqueViolation(err) {
			return err
		}
	}

	return err
}

func (s *Service) freeAlertSlug(ctx context.Context, orgUID, name string) (string, error) {
	existing, err := s.db.ListChannels(ctx, &models.ListIntegrationsFilter{OrganizationUID: orgUID})
	if err != nil {
		return "", err
	}

	taken := make(map[string]bool, len(existing))

	for _, conn := range existing {
		if conn.Slug != nil {
			taken[*conn.Slug] = true
		}
	}

	rule := slugs.Entity()

	return rule.Resolve(ctx, rule.Generate(name, alertSourceSlug),
		func(_ context.Context, slug string) (bool, error) { return taken[slug], nil })
}

// injectAlertToken adds the token of an alert source to the response, like the
// signing secret of a webhook: MaskCredentials hides it from everybody but the
// admins.
func (s *Service) injectAlertToken(
	ctx context.Context, conn *models.Integration, resp *IntegrationResponse,
) error {
	effective, err := s.loadDecryptedSettings(ctx, conn)
	if err != nil {
		return err
	}

	if resp.Settings == nil {
		resp.Settings = map[string]any{}
	}

	if token, ok := effective[SettingsKeyAlertToken].(string); ok && token != "" {
		resp.Settings[SettingsKeyAlertToken] = token
		resp.SettingsPrivateKeys = nil // The token is the only secret of the type.
	}

	return nil
}
