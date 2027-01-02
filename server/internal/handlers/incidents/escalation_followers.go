package incidents

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/notifications"
)

// escalationFollowersScanLimit bounds the audit rows read to find the
// integrations an incident's escalation steps notified. It is the most
// ListIncidentNotifications returns. Newest first, so a policy that repeats
// many times still shows every integration in its last cycles.
const escalationFollowersScanLimit = 500

// withEscalationFollowers adds to conns the integrations that an escalation
// step notified for this incident and that must also hear how it ends
// (notifications.SenderCapabilities.FollowsEscalation). An integration used
// only in a step is not attached to the check, so the usual fan-out misses it
// and its PagerDuty incident would stay open. Each integration appears once.
//
// Only acknowledgments and resolutions are followed: any other event returns
// conns unchanged.
func (s *Service) withEscalationFollowers(
	ctx context.Context, orgUID, incidentUID string, eventType models.EventType, conns []*models.Integration,
) []*models.Integration {
	if eventType != models.EventTypeIncidentAcknowledged && eventType != models.EventTypeIncidentResolved {
		return conns
	}

	rows, err := s.db.ListIncidentNotifications(ctx, orgUID, db.ListIncidentNotificationsFilter{
		IncidentUID: incidentUID,
		Source:      models.IncidentNotificationSourceEscalationConnection,
		Limit:       escalationFollowersScanLimit,
	})
	if err != nil {
		slog.WarnContext(ctx, "Failed to list the integrations notified by escalation steps",
			"incidentUid", incidentUID, "error", err)

		return conns
	}

	seen := make(map[string]bool, len(conns))
	for _, conn := range conns {
		seen[conn.UID] = true
	}

	// The row's status is not a filter: a failed or canceled delivery may still
	// have reached the provider, and closing an incident it does not have does
	// nothing.
	for _, row := range rows {
		if row.ConnectionUID == nil || seen[*row.ConnectionUID] ||
			!notifications.CapabilitiesForSender(models.ConnectionType(row.ChannelType)).FollowsEscalation {
			continue
		}

		seen[*row.ConnectionUID] = true

		conn, err := s.db.GetChannel(ctx, *row.ConnectionUID)
		if err != nil {
			// ErrNoRows: the integration was deleted since.
			if !errors.Is(err, sql.ErrNoRows) {
				slog.WarnContext(ctx, "Failed to load an integration notified by an escalation step",
					"connectionUid", *row.ConnectionUID, "incidentUid", incidentUID, "error", err)
			}

			continue
		}

		conns = append(conns, conn)
	}

	return conns
}
