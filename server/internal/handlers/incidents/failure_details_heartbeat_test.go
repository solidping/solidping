package incidents

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// The cause recorded for a missed heartbeat is its whole alert, and a relapse
// replaces it: it names a date.
func TestFailureDetails_MissedHeartbeat(t *testing.T) {
	t.Parallel()

	status := int(models.ResultStatusDown)
	result := func(day string) *models.Result {
		return &models.Result{Status: &status, Output: models.JSONMap{
			"message": "Heartbeat missed", "timezone": "Europe/Paris",
			"expectedAt": "2026-01-" + day + "T03:15:00+01:00", "deadlineAt": "2026-01-" + day + "T03:45:00+01:00",
		}}
	}

	details := failureDetails(result("06"))
	require.Contains(t, details[failureReasonDetailsKey], "Expected Tuesday 6 January")

	details = lastFailureDetails(details, result("08"))
	require.Contains(t, details[failureReasonDetailsKey], "Expected Thursday 8 January")

	details = lastFailureDetails(models.JSONMap{failureReasonDetailsKey: "first"}, &models.Result{Status: &status})
	require.Equal(t, "first", details[failureReasonDetailsKey])
}
