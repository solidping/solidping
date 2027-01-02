package incidentpublications_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/incidentpublications"
)

// audienceDB fails, when told to, the three reads that decide who receives a
// message.
type audienceDB struct {
	db.Service

	impactsErr, updatesErr error

	// pubErr fails the read of a publication that follows the one of its impacts.
	pubErr      error
	impactsRead bool
}

func (a *audienceDB) ListPublicationImpacts(
	ctx context.Context, orgUID, pubUID string,
) ([]*models.IncidentPublicationImpact, error) {
	if a.impactsErr != nil {
		return nil, a.impactsErr
	}

	a.impactsRead = true

	return a.Service.ListPublicationImpacts(ctx, orgUID, pubUID)
}

func (a *audienceDB) GetIncidentPublication(
	ctx context.Context, orgUID, uid string,
) (*models.IncidentPublication, error) {
	if a.pubErr != nil && a.impactsRead {
		return nil, a.pubErr
	}

	return a.Service.GetIncidentPublication(ctx, orgUID, uid)
}

func (a *audienceDB) ListStatusUpdates(
	ctx context.Context, orgUID string, filter models.StatusUpdatesFilter,
) ([]*models.StatusUpdate, error) {
	if a.updatesErr != nil {
		return nil, a.updatesErr
	}

	return a.Service.ListStatusUpdates(ctx, orgUID, filter)
}

// audienceSetup is a page whose incident messages are captured one by one.
type audienceSetup struct {
	*delSetup

	db   *audienceDB
	mail *countingNotifier
}

func newAudienceSetup(t *testing.T) *audienceSetup {
	t.Helper()

	dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	require.NoError(t, err)
	require.NoError(t, dbSvc.Initialize(t.Context()))
	t.Cleanup(func() { _ = dbSvc.Close() })

	return newAudienceSetupOn(t, dbSvc)
}

func newAudienceSetupOn(t *testing.T, dbSvc db.Service) *audienceSetup {
	t.Helper()

	faulty := &audienceDB{Service: dbSvc}
	s := &audienceSetup{
		delSetup: newDelSetup(t, faulty, models.AutoResolveIfUntouched), db: faulty, mail: newCountingNotifier(),
	}
	s.pubs.SetSubscriberNotifier(s.mail)

	return s
}

// next returns the components of the one message sent since the last call, and
// moves the clock on so that the storm cap never interferes.
func (s *audienceSetup) next() []string {
	s.t.Helper()

	select {
	case event := <-s.mail.events:
		s.clk.Advance(30 * time.Minute)

		return event.ComponentUIDs
	case <-time.After(5 * time.Second):
		s.t.Fatal("no message sent")

		return nil
	}
}

func (s *audienceSetup) create(body string, impacts ...incidentpublications.ComponentImpactRequest) string {
	s.t.Helper()

	req := &incidentpublications.CreatePublicationRequest{Title: "Trouble", Components: impacts}
	if body != "" {
		req.BodyMarkdown = &body
	}

	created, err := s.pubs.CreatePublication(s.t.Context(), s.org.Slug, s.page.UID, s.userUID, req)
	require.NoError(s.t, err)

	return created.UID
}

func (s *audienceSetup) update(pubUID, kind string, impacts ...incidentpublications.ComponentImpactRequest) []string {
	s.t.Helper()

	_, err := s.pubs.AppendUpdate(s.t.Context(), s.org.Slug, s.page.UID, pubUID, s.userUID,
		&incidentpublications.AppendUpdateRequest{Kind: kind, BodyMarkdown: "News.", Components: impacts})
	require.NoError(s.t, err)

	return s.next()
}

// TestAudienceFollowsTheIncident: whoever got the opening gets the end, and the
// followers of a component added on the way get what comes next.
func TestAudienceFollowsTheIncident(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := newAudienceSetup(t)
	_, api := s.addResource("api", "API")
	_, web := s.addResource("web", "Website")

	pub := s.create("Investigating.", set(api, models.ComponentImpactMajor))
	r.Equal([]string{api.UID}, s.next(), "opening")
	r.Equal([]string{api.UID}, s.update(pub, "identified"), "text only")

	both := []string{api.UID, web.UID}
	r.ElementsMatch(both, s.update(pub, "identified", set(web, models.ComponentImpactDegraded)), "extension")
	r.ElementsMatch(both, s.update(pub, "monitoring", set(api, models.ComponentImpactOperational)), "API recovers")
	r.ElementsMatch(both, s.update(pub, "resolved"), "end")
}

// TestAudienceOfAnIncidentOpenedWithoutComponent: everybody got the opening, so
// everybody gets the rest.
func TestAudienceOfAnIncidentOpenedWithoutComponent(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := newAudienceSetup(t)
	_, api := s.addResource("api", "API")

	pub := s.create("Something is wrong.")
	r.Empty(s.next())
	r.Empty(s.update(pub, "identified", set(api, models.ComponentImpactMajor)), "a component is added")
	r.Empty(s.update(pub, "resolved"))
}

// TestAudienceOfAnIncidentCreatedWithoutText: it did open with components.
func TestAudienceOfAnIncidentCreatedWithoutText(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := newAudienceSetup(t)
	_, api := s.addResource("api", "API")

	pub := s.create("", set(api, models.ComponentImpactMajor))
	s.clk.Advance(time.Minute)
	r.Equal([]string{api.UID}, s.update(pub, "identified"))
	r.Equal([]string{api.UID}, s.update(pub, "resolved"))
}

// TestAudienceOfAnAutomaticIncident: the automation threads the levels on its
// opening like a person does.
func TestAudienceOfAnAutomaticIncident(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := newAudienceSetup(t)
	check, api := s.addResource("api", "API")
	s.addResource("web", "Website")

	incident := s.open(check)
	r.Equal([]string{api.UID}, s.next())
	s.recover(incident)
	r.Equal([]string{api.UID}, s.next())
}

// TestAudienceThatCannotBeRead: everybody, a message too many beats a missed
// outage.
func TestAudienceThatCannotBeRead(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := newAudienceSetup(t)
	_, api := s.addResource("api", "API")

	pub := s.create("Investigating.", set(api, models.ComponentImpactMajor))
	r.Equal([]string{api.UID}, s.next())

	s.db.impactsErr = errInjected
	r.Empty(s.update(pub, "identified"))

	s.db.impactsErr, s.db.updatesErr = nil, errInjected
	r.Empty(s.update(pub, "identified"))

	s.db.updatesErr, s.db.pubErr, s.db.impactsRead = nil, errInjected, false
	r.Empty(s.update(pub, "identified"))

	s.db.pubErr = nil
	r.Equal([]string{api.UID}, s.update(pub, "identified"))
}

// TestAudienceOfALongThread: the opening is found beyond the first page of
// updates.
func TestAudienceOfALongThread(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := newAudienceSetup(t)
	_, api := s.addResource("api", "API")

	pub := s.create("Something is wrong.")
	r.Empty(s.next())
	r.Empty(s.update(pub, "identified", set(api, models.ComponentImpactMajor)))

	for range 200 {
		update := models.NewStatusUpdate(s.org.UID, s.page.UID, s.userUID)
		update.Kind, update.Title = models.StatusUpdateKindInfo, "News"
		update.IncidentPublicationUID = &pub
		update.PublishedAt = s.clk.Now()
		r.NoError(s.db.CreateStatusUpdate(t.Context(), update))
	}

	r.Empty(s.update(pub, "resolved"))
}
