package system

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

func TestApplyActivationEvent(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	at := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)

	var row ActivationFunnelRow

	applyActivationEvent(&row, &models.Event{EventType: models.EventTypeCheckCreated, CreatedAt: at})
	r.Equal(ActivationFunnelRow{}, row, "not a milestone")

	applyActivationEvent(&row, &models.Event{EventType: models.EventTypeOrgActivationSignupCompleted, CreatedAt: at})
	applyActivationEvent(&row, &models.Event{EventType: models.EventTypeOrgActivationFirstIncidentPaged, CreatedAt: at})
	r.Equal(ActivationFunnelRow{SignupAt: &at, FirstIncidentAt: &at}, row)
}
