package dbcontract

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// seedOtherOrgFlagCheck creates a second org with a check that has an active
// incident, returning the check UID — for the cross-org-leak assertion.
func seedOtherOrgFlagCheck(t *testing.T, svc db.Service) string {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)

	otherOrg := models.NewOrganization("flags-other-org", "Other Org")
	must.NoError(svc.CreateOrganization(ctx, otherOrg))
	check := models.NewCheck(otherOrg.UID, "flags-other-org-check", "http")
	must.NoError(svc.CreateCheck(ctx, check))
	incident := models.NewIncident(otherOrg.UID, check.UID, time.Now(), "other-org outage")
	must.NoError(svc.CreateIncident(ctx, incident))

	return check.UID
}

// runOpenIncidentFlags covers ListOpenIncidentFlagsByCheckUIDs on both
// dialects: one batched query answering "does this check have an active
// incident, and is it a rollup child / paging-suppressed?".
func runOpenIncidentFlags(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	healthy := models.NewCheck(fix.org.UID, "flags-healthy", "http")
	paged := models.NewCheck(fix.org.UID, "flags-paged", "http")
	rolledUp := models.NewCheck(fix.org.UID, "flags-rolled-up", "http")
	suppressed := models.NewCheck(fix.org.UID, "flags-suppressed", "http")
	resolved := models.NewCheck(fix.org.UID, "flags-resolved", "http")
	for _, check := range []*models.Check{healthy, paged, rolledUp, suppressed, resolved} {
		must.NoError(svc.CreateCheck(ctx, check))
	}

	// Plain active incident: Open, not rolled up.
	plain := models.NewIncident(fix.org.UID, paged.UID, time.Now(), "plain outage")
	must.NoError(svc.CreateIncident(ctx, plain))

	// Rollup child: caused_by_incident_uid points at the root cause.
	child := models.NewIncident(fix.org.UID, rolledUp.UID, time.Now(), "rolled-up outage")
	child.CausedByIncidentUID = &plain.UID
	must.NoError(svc.CreateIncident(ctx, child))

	// Paging-suppressed active incident: rolled up without a cause pointer.
	suppressedIncident := models.NewIncident(fix.org.UID, suppressed.UID, time.Now(), "suppressed outage")
	suppressedIncident.PagingSuppressed = true
	must.NoError(svc.CreateIncident(ctx, suppressedIncident))

	// A resolved incident must not count as open.
	resolvedIncident := models.NewIncident(fix.org.UID, resolved.UID, time.Now(), "resolved outage")
	must.NoError(svc.CreateIncident(ctx, resolvedIncident))
	resolvedState := models.IncidentStateResolved
	must.NoError(svc.UpdateIncident(ctx, resolvedIncident.UID, &models.IncidentUpdate{State: &resolvedState}))

	otherOrgCheckUID := seedOtherOrgFlagCheck(t, svc)

	got, err := svc.ListOpenIncidentFlagsByCheckUIDs(ctx, fix.org.UID, []string{
		healthy.UID, paged.UID, rolledUp.UID, suppressed.UID, resolved.UID, otherOrgCheckUID,
	})
	must.NoError(err)

	must.False(got[healthy.UID].Open)
	must.False(got[healthy.UID].RolledUp)

	must.True(got[paged.UID].Open)
	must.False(got[paged.UID].RolledUp)

	must.True(got[rolledUp.UID].Open)
	must.True(got[rolledUp.UID].RolledUp)

	must.True(got[suppressed.UID].Open)
	must.True(got[suppressed.UID].RolledUp)

	must.False(got[resolved.UID].Open)
	must.False(got[resolved.UID].RolledUp)

	// A different org's incident must never leak across the org boundary.
	must.False(got[otherOrgCheckUID].Open)

	// Empty input is an empty map, not an error.
	empty, err := svc.ListOpenIncidentFlagsByCheckUIDs(ctx, fix.org.UID, nil)
	must.NoError(err)
	must.Empty(empty)
}

// runOpenIncidentFlagsAfterDegraded: an outage that followed a degraded
// incident of its own check points at it as provenance. The outage is a root
// one, so it is open and not rolled up.
func runOpenIncidentFlagsAfterDegraded(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	check := models.NewCheck(fix.org.UID, "flags-escalated", "http")
	must.NoError(svc.CreateCheck(ctx, check))

	degraded := models.NewIncident(fix.org.UID, check.UID, time.Now(), "degraded")
	degraded.Kind = models.IncidentKindDegraded
	must.NoError(svc.CreateIncident(ctx, degraded))

	resolvedState := models.IncidentStateResolved
	must.NoError(svc.UpdateIncident(ctx, degraded.UID, &models.IncidentUpdate{State: &resolvedState}))

	outage := models.NewIncident(fix.org.UID, check.UID, time.Now(), "outage after degraded")
	outage.CausedByIncidentUID = &degraded.UID
	must.NoError(svc.CreateIncident(ctx, outage))

	got, err := svc.ListOpenIncidentFlagsByCheckUIDs(ctx, fix.org.UID, []string{check.UID})
	must.NoError(err)
	must.True(got[check.UID].Open)
	must.False(got[check.UID].RolledUp, "a degraded incident of the same check is not a rollup parent")

	// Rolled up for real, it is flagged whatever it pointed at before.
	suppressed := true
	must.NoError(svc.UpdateIncident(ctx, outage.UID, &models.IncidentUpdate{PagingSuppressed: &suppressed}))

	got, err = svc.ListOpenIncidentFlagsByCheckUIDs(ctx, fix.org.UID, []string{check.UID})
	must.NoError(err)
	must.True(got[check.UID].RolledUp)
}
