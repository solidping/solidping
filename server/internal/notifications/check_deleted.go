package notifications

import "github.com/fclairamb/solidping/server/internal/db/models"

// Wording for an incident closed because its check was deleted (spec
// 2026-10-08-02). Like a degraded incident closed by turning detection off, it
// must not say the check recovered: nobody knows, the check is simply gone.
const (
	checkDeletedTag      = "[CHECK DELETED] "
	recoveredTag         = "[RECOVERED] "
	checkDeletedSentence = "The check was deleted, so this incident was closed. It did not necessarily recover."

	// Same idea for a check disabled by hand with resolveOpenIncidents (spec
	// 2026-10-23-01).
	checkDisabledTag      = "[CHECK DISABLED] "
	checkDisabledSentence = "The check was disabled, so this incident was closed. It did not necessarily recover."

	// Same idea for an alert source deleted or disabled while its alerts were
	// open (spec 2027-01-02-02): their end can no longer arrive.
	sourceRemovedTag      = "[SOURCE REMOVED] "
	sourceRemovedSentence = "The alert source was deleted or disabled, so this incident was closed. " +
		"The alert did not necessarily end."
)

// ResolvedByCheckDisable reports whether the incident was closed because its
// check was disabled.
func ResolvedByCheckDisable(incident *models.Incident) bool {
	return incident != nil && incident.ResolutionType != nil &&
		*incident.ResolutionType == models.ResolutionTypeCheckDisabled
}

// ResolvedBySourceRemoval reports whether the incident was closed because the
// alert source that opened it was deleted or disabled.
func ResolvedBySourceRemoval(incident *models.Incident) bool {
	return incident != nil && incident.ResolutionType != nil &&
		*incident.ResolutionType == models.ResolutionTypeSourceRemoved
}

// closedWithoutRecovery is true when the incident was closed because its check
// was deleted or disabled, or its alert source removed: nothing says that the
// problem ended.
func closedWithoutRecovery(incident *models.Incident) bool {
	return ResolvedByCheckDeletion(incident) || ResolvedByCheckDisable(incident) || ResolvedBySourceRemoval(incident)
}

// closedSentence is the one-line reason for a closedWithoutRecovery incident.
func closedSentence(incident *models.Incident) string {
	if ResolvedBySourceRemoval(incident) {
		return sourceRemovedSentence
	}

	if isQuietIncident(incident) {
		return "The check was " + closedKind(incident) + ". It did not necessarily recover."
	}

	if ResolvedByCheckDisable(incident) {
		return checkDisabledSentence
	}

	return checkDeletedSentence
}

// closedTag is the title prefix for a closedWithoutRecovery incident.
func closedTag(incident *models.Incident) string {
	if ResolvedBySourceRemoval(incident) {
		return sourceRemovedTag
	}

	if ResolvedByCheckDisable(incident) {
		return checkDisabledTag
	}

	return checkDeletedTag
}

// ResolvedByCheckDeletion reports whether the incident was closed because its
// check was deleted.
func ResolvedByCheckDeletion(incident *models.Incident) bool {
	return incident != nil && incident.ResolutionType != nil &&
		*incident.ResolutionType == models.ResolutionTypeCheckDeleted
}

// resolvedTag is the title prefix of a resolved notification: "[RECOVERED] ",
// "[CHECK DELETED] " when the check was deleted rather than recovered (or
// "[SOURCE REMOVED] " for an alert whose source is gone), and for
// a degraded incident "[STEADY AGAIN] " (nothing was down, so nothing
// "recovered"), "[DEGRADED DETECTION OFF] " when detection was turned off, or
// "[NEW USUAL RESPONSE TIME] " when the slow response time became the usual one.
func resolvedTag(incident *models.Incident) string {
	if closedWithoutRecovery(incident) {
		return closedTag(incident)
	}

	if isDegradedIncident(incident) {
		if degradedTurnedOff(incident) {
			return degradedTurnedOffTag
		}

		if degradedNewUsual(incident) {
			return degradedNewUsualTag
		}

		return degradedClearedTag
	}

	return recoveredTag
}

// closedKind ("deleted", "disabled" or "sourceRemoved") and closedPill
// ("checkDeleted", "checkDisabled" or "sourceRemoved") pick the email i18n keys
// of a closedWithoutRecovery incident.
func closedKind(incident *models.Incident) string {
	if ResolvedBySourceRemoval(incident) {
		return "sourceRemoved"
	}

	if ResolvedByCheckDisable(incident) {
		return "disabled"
	}

	return "deleted"
}

func closedPill(incident *models.Incident) string {
	if ResolvedBySourceRemoval(incident) {
		return "sourceRemoved"
	}

	if ResolvedByCheckDisable(incident) {
		return "checkDisabled"
	}

	return "checkDeleted"
}
