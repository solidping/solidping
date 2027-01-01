package models_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/utils/timeutils"
)

func TestHeartbeatSettings(t *testing.T) {
	t.Parallel()

	cron, zone, grace, maxRun, other := "@daily", "UTC", 0, 60, 120
	full := models.HeartbeatSettings{
		CronExpression: &cron, CronTimezone: &zone, GraceSeconds: &grace, MaxRunSeconds: &maxRun,
	}
	longer := full
	longer.MaxRunSeconds = &other

	require.True(t, full.Equal(&full))
	require.False(t, full.Equal(&longer))
	require.True(t, full.SameSchedule(&longer))
	require.False(t, full.SameSchedule(&models.HeartbeatSettings{}))

	require.True(t, (&models.HeartbeatSettings{GraceSeconds: &grace}).ByDeadline(), "0 seconds is a grace time")
	require.False(t, (&models.HeartbeatSettings{MaxRunSeconds: &maxRun}).ByDeadline())

	require.True(t, (&models.Check{Type: "heartbeat", HeartbeatSettings: full}).HeartbeatByDeadline())
	require.False(t, (&models.Check{Type: "email", HeartbeatSettings: full}).HeartbeatByDeadline())
}

func TestStaleThreshold_LeavesRoomForTheGraceAndTheRun(t *testing.T) {
	t.Parallel()

	grace, maxRun := 1800, 3600
	plain := models.Check{Type: "heartbeat", Period: timeutils.Duration(24 * time.Hour)}
	withGrace := plain
	withGrace.HeartbeatSettings = models.HeartbeatSettings{GraceSeconds: &grace, MaxRunSeconds: &maxRun}

	require.Equal(t, 90*time.Minute, withGrace.StaleThreshold()-plain.StaleThreshold())
}
