package incidentpublications_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// A quiet incident is never announced on a status page, even with
// auto-publish on (spec 2026-12-27-01).
func TestQuietIncidentDoesNotAutoPublish(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newPubSetup(t, setupOptions{autoPublish: true})

	s.check.QuietIncidents = true
	s.submit(models.ResultStatusDown)
	r.Zero(publicationCount(t, s, s.org.UID))

	incident, err := s.dbSvc.FindActiveIncidentByCheckUID(t.Context(), s.check.UID)
	r.NoError(err)
	r.NotNil(incident)
	r.True(incident.Quiet)

	// Positive control: the same page announces the outage of an ordinary check.
	s.submit(models.ResultStatusUp)
	s.check.QuietIncidents = false
	s.submit(models.ResultStatusDown)
	r.Equal(1, publicationCount(t, s, s.org.UID))
}
