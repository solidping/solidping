package models

import "time"

// PublicFailureDelay is how long a check must have been failing before a
// status page stops hiding the failure (issue #1826). It equals the default
// confirmation period on purpose: with the default settings a failure is
// confirmed, and an incident opens, no later than this delay, so only a check
// with a longer confirmation period ever reads "degraded" because of it. A
// blip shorter than the delay stays private.
const PublicFailureDelay = 2 * time.Minute

// CheckStatusView selects which status a status count speaks of.
type CheckStatusView int

const (
	// CheckStatusViewInternal counts the stored status, as the dashboard
	// shows it: a failure being confirmed is CheckStatusValidating.
	CheckStatusViewInternal CheckStatusView = iota
	// CheckStatusViewPublic counts Check.PublicStatus, as a status page shows
	// it: a failure observed for PublicFailureDelay is CheckStatusDegraded.
	CheckStatusViewPublic
)

// PublicStatus is the check's status as a status page may show it: the stored
// one, except that a failure still being confirmed reads degraded once results
// have shown it for PublicFailureDelay. Before that it stays validating, which
// the public vocabulary speaks as "up".
//
// The delay runs from the edge into the failure (StatusChangedAt, which
// validating <-> down does not move) to the last result, never to the current
// time: one failed result of a check that runs every hour must not turn the
// page amber two minutes later, with nothing new observed.
//
// A pending sample (spec 2026-12-16-21) has never worked: it stays hidden.
//
// The status counts of CheckStatusViewPublic express the same rule in SQL
// (publicStatusExpr of each dialect): change them together. The db contract
// suite compares them.
func (c *Check) PublicStatus() CheckStatus {
	if c.Status != CheckStatusValidating || c.IsPendingSample() ||
		c.StatusChangedAt == nil || c.LastResultAt == nil ||
		c.LastResultAt.Sub(*c.StatusChangedAt) < PublicFailureDelay {
		return c.Status
	}

	return CheckStatusDegraded
}
