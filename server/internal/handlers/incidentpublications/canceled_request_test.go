package incidentpublications_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/incidentpublications"
)

// narrativeFaultDB counts, and optionally fails, the two per-publication reads
// of a listing: the component impacts and the updates.
type narrativeFaultDB struct {
	faultyDB

	readErr     error
	impactReads int
	updateReads int
}

func (f *narrativeFaultDB) ListPublicationImpacts(
	ctx context.Context, orgUID, pubUID string,
) ([]*models.IncidentPublicationImpact, error) {
	f.impactReads++

	if f.readErr != nil {
		return nil, f.readErr
	}

	return f.Service.ListPublicationImpacts(ctx, orgUID, pubUID)
}

func (f *narrativeFaultDB) ListStatusUpdates(
	ctx context.Context, orgUID string, filter models.StatusUpdatesFilter,
) ([]*models.StatusUpdate, error) {
	f.updateReads++

	if f.readErr != nil {
		return nil, f.readErr
	}

	return f.Service.ListStatusUpdates(ctx, orgUID, filter)
}

const narrativePublications = 3

// newNarrativeSetup is a page with several open publications, served by a
// service that reads through the returned database and logs to the buffer.
func newNarrativeSetup(t *testing.T) (*delSetup, *narrativeFaultDB, *bytes.Buffer) {
	t.Helper()

	r := require.New(t)

	dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(t.Context()))
	t.Cleanup(func() { _ = dbSvc.Close() })

	setup := newDelSetup(t, dbSvc, models.AutoResolveIfUntouched)

	for range narrativePublications {
		body := "We are looking into it."
		_, err = setup.pubs.CreatePublication(t.Context(), setup.org.Slug, setup.page.UID, setup.userUID,
			&incidentpublications.CreatePublicationRequest{Title: "Acme API is slow", BodyMarkdown: &body})
		r.NoError(err)
	}

	fault := &narrativeFaultDB{faultyDB: faultyDB{Service: dbSvc}}
	buf := &bytes.Buffer{}
	setup.pubs = incidentpublications.NewService(fault, setup.clk, nil)
	setup.pubs.SetLogger(slog.New(slog.NewTextHandler(buf, nil)))

	return setup, fault, buf
}

// TestListingsStopQuietlyWhenTheRequestIsCanceled: a visitor who leaves while
// the publications are being read is not a server fault. Nothing is logged, and
// the remaining publications are not read.
func TestListingsStopQuietlyWhenTheRequestIsCanceled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		list func(ctx context.Context, setup *delSetup) (int, error)
	}{
		{"public incidents", func(ctx context.Context, setup *delSetup) (int, error) {
			out, err := setup.pubs.ListPublicIncidents(ctx, setup.page, true)

			return len(out), err
		}},
		{"operator publications", func(ctx context.Context, setup *delSetup) (int, error) {
			out, err := setup.pubs.ListPublications(ctx, setup.org.Slug, setup.page.UID,
				incidentpublications.ListOptions{})

			return len(out), err
		}},
		{"publications of an incident", func(ctx context.Context, setup *delSetup) (int, error) {
			// An empty incident UID does not filter: every publication is listed.
			out, err := setup.pubs.ListForIncident(ctx, setup.org.Slug, "")

			return len(out), err
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			setup, fault, buf := newNarrativeSetup(t)

			// Positive control: a live request reads every publication.
			count, err := tc.list(t.Context(), setup)
			r.NoError(err)
			r.Equal(narrativePublications, count)
			r.Equal(narrativePublications, fault.impactReads)

			reqCtx, leave := context.WithCancel(t.Context())
			defer leave()

			fault.impactReads = 0
			fault.afterList = leave

			_, err = tc.list(reqCtx, setup)
			r.ErrorIs(err, context.Canceled)
			r.Empty(buf.String())
			r.Equal(1, fault.impactReads, "the listing stops at the publication being read")
		})
	}
}

// TestPublicIncidentsLogRealReadFailures: a database failure, or a cancellation
// that did not come from the request, is still logged for every publication and
// still does not fail the listing.
func TestPublicIncidentsLogRealReadFailures(t *testing.T) {
	t.Parallel()

	for name, readErr := range map[string]error{
		"database failure":                    errInjected,
		"canceled error on a live request":    context.Canceled,
		"deadline exceeded on a live request": context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			setup, fault, buf := newNarrativeSetup(t)
			fault.readErr = readErr

			out, err := setup.pubs.ListPublicIncidents(t.Context(), setup.page, true)
			r.NoError(err)
			r.Len(out, narrativePublications)
			r.Equal(narrativePublications, fault.updateReads)

			logs := buf.Bytes()
			r.Equal(narrativePublications,
				bytes.Count(logs, []byte(`level=WARN msg="impacts: failed to load component impacts"`)))
			r.Equal(narrativePublications,
				bytes.Count(logs, []byte(`level=WARN msg="failed to load publication updates"`)))
			r.Contains(buf.String(), readErr.Error())
		})
	}
}
