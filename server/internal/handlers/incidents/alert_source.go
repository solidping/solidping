package incidents

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/realtime"
)

// Alert sources (spec 2027-01-02-02): another tool posts its alerts, and each
// alert group opens one declared incident that carries the integration it came
// from. The source closes what it opened; a person can too.

const (
	// MaxOpenAlertIncidents bounds the open incidents of one source: a tool
	// that generates a new key per message must not fill the organization.
	MaxOpenAlertIncidents = 100
	// maxAlertKeyBytes is the longest key stored as it is. PostgreSQL refuses an
	// index row over 8 KB, and a group key holds every label of group_by.
	maxAlertKeyBytes = 200
	// alertOpenAttempts bounds the open/update loop: each turn is lost only to
	// another message about the same alert.
	alertOpenAttempts = 5

	detailsKeyAlerts           = "alerts"
	detailsKeyAlertCount       = "alertCount"
	detailsKeyAlertExternalURL = "externalUrl"

	payloadKeyAlertSourceUID  = "alert_source_uid"
	payloadKeyAlertSourceName = "alert_source_name"
	viaAlertSource            = "alert_source"
)

var (
	// ErrTooManyOpenAlerts is returned when a source that already has
	// MaxOpenAlertIncidents open incidents would open one more.
	ErrTooManyOpenAlerts = errors.New("too many open incidents for this alert source")

	errAlertContended = errors.New("the alert kept changing state")
)

// AlertResult says what a message of an alert source did.
type AlertResult string

// Results of ReceiveAlert.
const (
	AlertOpened   AlertResult = "opened"
	AlertUpdated  AlertResult = "updated"
	AlertResolved AlertResult = "resolved"
	AlertIgnored  AlertResult = "ignored"
)

// SourceAlert is one message of an alert source, already read and bounded.
type SourceAlert struct {
	// Key identifies the alert in the tool, whatever its length.
	Key         string
	Ended       bool
	Title       string
	Description string
	ExternalURL string
	// Alerts is the list shown on the incident (bounded by the parser), and
	// AlertCount how many the message really had.
	Alerts     []any
	AlertCount int
}

// details is the part of the incident's details the alert owns.
func (a *SourceAlert) details(current models.JSONMap) models.JSONMap {
	out := make(models.JSONMap, len(current)+3)
	for key, value := range current {
		out[key] = value
	}

	out[detailsKeyAlertCount] = a.AlertCount
	out[detailsKeyAlerts] = a.Alerts

	if a.Alerts == nil {
		out[detailsKeyAlerts] = []any{}
	}

	if a.ExternalURL != "" {
		out[detailsKeyAlertExternalURL] = a.ExternalURL
	}

	return out
}

// storedAlertKey is the alert_key of a tool's key: itself, or its hash when it
// is too long to index.
func storedAlertKey(key string) string {
	if len(key) <= maxAlertKeyBytes {
		return key
	}

	sum := sha256.Sum256([]byte(key))

	return "sha256:" + hex.EncodeToString(sum[:])
}

// ReceiveAlert opens, updates or closes the incident of one alert of source.
// The returned incident is nil when nothing was open and the alert ended.
func (s *Service) ReceiveAlert(
	ctx context.Context, source *models.Integration, alert *SourceAlert,
) (AlertResult, *models.Incident, error) {
	// A tool that hangs up must not leave an incident nobody was told about:
	// its next message would only update it.
	ctx = context.WithoutCancel(ctx)
	key := storedAlertKey(alert.Key)

	for range alertOpenAttempts {
		incident, err := s.db.FindActiveAlertIncident(ctx, source.UID, key)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", nil, fmt.Errorf("find the incident of the alert: %w", err)
		}

		found := err == nil

		if alert.Ended {
			return s.endAlert(ctx, source, incident, found, alert)
		}

		if found {
			updated, refreshErr := s.refreshAlertIncident(ctx, incident, alert)
			if refreshErr != nil {
				return "", nil, refreshErr
			}

			if updated {
				return AlertUpdated, incident, nil
			}

			continue // Closed since it was read: this message opens a new one.
		}

		incident, err = s.openAlertIncident(ctx, source, key, alert)
		if db.IsUniqueViolation(err) {
			continue // Another message about the same alert won: update its incident.
		}

		if err != nil {
			return "", nil, err
		}

		return AlertOpened, incident, nil
	}

	return "", nil, errAlertContended
}

func (s *Service) endAlert(
	ctx context.Context, source *models.Integration, incident *models.Incident, found bool, alert *SourceAlert,
) (AlertResult, *models.Incident, error) {
	if !found {
		return AlertIgnored, nil, nil
	}

	details := alert.details(incident.Details)

	resolved, err := s.resolveAlertIncident(ctx, source, incident, models.ResolutionTypeAuto, "", &details)
	if err != nil {
		return "", nil, err
	}

	if !resolved {
		return AlertIgnored, nil, nil
	}

	return AlertResolved, incident, nil
}

// refreshAlertIncident replaces the list of alerts of an open incident. The
// title and the description are left alone: a person may have edited them. It
// reports false when the incident closed meanwhile.
func (s *Service) refreshAlertIncident(
	ctx context.Context, incident *models.Incident, alert *SourceAlert,
) (bool, error) {
	details := alert.details(incident.Details)

	updated, err := s.db.UpdateActiveIncident(ctx, incident.UID, &models.IncidentUpdate{Details: &details})
	if err != nil {
		return false, fmt.Errorf("refresh the incident of the alert: %w", err)
	}

	if updated {
		incident.Details = details
		s.rt.Publish(ctx, incident.OrganizationUID, incident.CheckUID, realtime.KindIncidents)
	}

	return updated, nil
}

func (s *Service) openAlertIncident(
	ctx context.Context, source *models.Integration, key string, alert *SourceAlert,
) (*models.Incident, error) {
	_, open, err := s.db.ListIncidents(ctx, &models.ListIncidentsFilter{
		OrganizationUID: source.OrganizationUID,
		IntegrationUID:  source.UID,
		States:          []models.IncidentState{models.IncidentStateActive},
		Limit:           1,
	})
	if err != nil {
		return nil, fmt.Errorf("count the open incidents of the source: %w", err)
	}

	if open >= MaxOpenAlertIncidents {
		return nil, ErrTooManyOpenAlerts
	}

	incident := models.NewIncident(source.OrganizationUID, "", s.clock.Now(), alert.Title)
	incident.Source = models.IncidentSourceDeclared
	incident.IntegrationUID = &source.UID
	incident.AlertKey = &key
	incident.Details = alert.details(nil)

	if alert.Description != "" {
		incident.Description = &alert.Description
	}

	if err := s.db.CreateIncident(ctx, incident); err != nil {
		return nil, fmt.Errorf("create the incident of the alert: %w", err)
	}

	payload := alertSourcePayload(source)
	payload[keyStartedAt] = incident.StartedAt
	s.emitAlertEvent(ctx, models.EventTypeIncidentCreated, incident, payload)

	slog.InfoContext(ctx, "Incident opened by an alert source",
		"incident_uid", incident.UID, "integration_uid", source.UID)

	s.closeIfSourceRemoved(ctx, source, incident)

	return incident, nil
}

// closeIfSourceRemoved closes an incident whose source was deleted or disabled
// while the message was handled: ResolveOnAlertSourceRemoved may have listed
// the open incidents just before this one was inserted.
func (s *Service) closeIfSourceRemoved(ctx context.Context, source *models.Integration, incident *models.Incident) {
	current, err := s.db.GetChannel(ctx, source.UID)
	if err == nil && current.Enabled {
		return
	}

	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.WarnContext(ctx, "Failed to re-read an alert source", "integration_uid", source.UID, "error", err)

		return
	}

	if _, err := s.resolveAlertIncident(
		ctx, source, incident, models.ResolutionTypeSourceRemoved, "", nil,
	); err != nil {
		slog.WarnContext(ctx, "Failed to close the incident of a removed alert source",
			"incident_uid", incident.UID, "error", err)
	}
}

// ResolveOnAlertSourceRemoved closes the open incidents of an alert source that
// was deleted or disabled: their end can no longer arrive. One that fails does
// not keep the others open; the caller can call again for what is left.
func (s *Service) ResolveOnAlertSourceRemoved(ctx context.Context, source *models.Integration) error {
	open, _, err := s.db.ListIncidents(ctx, &models.ListIncidentsFilter{
		OrganizationUID: source.OrganizationUID,
		IntegrationUID:  source.UID,
		States:          []models.IncidentState{models.IncidentStateActive},
	})
	if err != nil {
		return fmt.Errorf("list the open incidents of the source: %w", err)
	}

	actorUID := audit.ActorFromContext(ctx).UserUID

	var errs []error

	for _, incident := range open {
		if _, err := s.resolveAlertIncident(
			ctx, source, incident, models.ResolutionTypeSourceRemoved, actorUID, nil,
		); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// resolveAlertIncident closes an open incident of a source and announces it
// once: it reports false when somebody else closed it first.
func (s *Service) resolveAlertIncident(
	ctx context.Context, source *models.Integration, incident *models.Incident,
	resolutionType, actorUID string, details *models.JSONMap,
) (bool, error) {
	now := s.clock.Now()
	state := models.IncidentStateResolved
	update := models.IncidentUpdate{
		State: &state, ResolvedAt: &now, ResolutionType: &resolutionType, Details: details,
	}

	if actorUID != "" {
		update.ResolvedBy = &actorUID
	}

	resolved, err := s.db.UpdateActiveIncident(ctx, incident.UID, &update)
	if err != nil {
		return false, fmt.Errorf("resolve incident %s: %w", incident.UID, err)
	}

	if !resolved {
		return false, nil
	}

	incident.State = state
	incident.ResolvedAt = &now
	incident.ResolutionType = &resolutionType
	incident.ResolvedBy = update.ResolvedBy

	if details != nil {
		incident.Details = *details
	}

	// Cancel BEFORE emitting, or the sweep also drops the announcement about to
	// be queued.
	s.cancelPendingNotifications(ctx, incident.UID, nil)

	payload := alertSourcePayload(source)
	payload[keyResolutionType] = resolutionType
	payload[keyResolvedAt] = now
	payload[keyDurationSeconds] = int64(now.Sub(incident.StartedAt) / time.Second)

	if actorUID != "" {
		payload[payloadKeyActorUID] = actorUID
	}

	s.emitAlertEvent(ctx, models.EventTypeIncidentResolved, incident, payload)
	s.publishResolved(ctx, incident)

	// A person may have added checks to the incident: theirs are re-evaluated
	// as when a person resolves it.
	if err := s.reEvaluateRollupChildren(ctx, incident); err != nil {
		slog.WarnContext(ctx, "Failed to re-evaluate the children of an alert incident",
			"incident_uid", incident.UID, "error", err)
	}

	return true, nil
}

func alertSourcePayload(source *models.Integration) models.JSONMap {
	return models.JSONMap{
		payloadKeyVia:             viaAlertSource,
		payloadKeySource:          models.IncidentSourceDeclared,
		payloadKeyAlertSourceUID:  source.UID,
		payloadKeyAlertSourceName: source.Name,
	}
}

// emitAlertEvent records a lifecycle event and queues its notifications. When
// the event cannot be written the notifications still go out: the tool will
// not send this transition again.
func (s *Service) emitAlertEvent(
	ctx context.Context, eventType models.EventType, incident *models.Incident, payload models.JSONMap,
) {
	err := s.emitEvent(ctx, incident.OrganizationUID, eventType, incident, payload)
	if err == nil {
		return
	}

	slog.ErrorContext(ctx, "Failed to record the event of an alert incident",
		"incident_uid", incident.UID, "event_type", eventType, "error", err)

	if err := s.queueLifecycleNotifications(ctx, incident.OrganizationUID, eventType, incident, payload); err != nil {
		slog.ErrorContext(ctx, "Failed to notify an alert incident", "incident_uid", incident.UID, "error", err)
	}
}

// AlertSourceResponse names the alert source of an incident.
type AlertSourceResponse struct {
	UID  string `json:"uid"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// applyAlertSources names the alert source of the incidents that have one, in
// one query whatever the page size. A deleted source is still named.
func (s *Service) applyAlertSources(
	ctx context.Context, orgUID string, incidents []*models.Incident, responses []*IncidentResponse,
) {
	seen := make(map[string]bool)

	var uids []string

	for _, incident := range incidents {
		if uid := incident.AlertSourceUID(); uid != "" && !seen[uid] {
			seen[uid] = true
			uids = append(uids, uid)
		}
	}

	if len(uids) == 0 {
		return
	}

	sources, err := s.db.ListChannelsByUIDsIncludingDeleted(ctx, orgUID, uids)
	if err != nil {
		slog.WarnContext(ctx, "Failed to load the alert sources of incidents", "error", err)
	}

	byUID := make(map[string]*models.Integration, len(sources))
	for _, source := range sources {
		byUID[source.UID] = source
	}

	for i, incident := range incidents {
		uid := incident.AlertSourceUID()
		if uid == "" {
			continue
		}

		// Still an alert, even when its source could not be loaded.
		response := &AlertSourceResponse{UID: uid}

		if source := byUID[uid]; source != nil {
			response.Name = source.Name
			if source.Slug != nil {
				response.Slug = *source.Slug
			}
		}

		responses[i].AlertSource = response
	}
}
