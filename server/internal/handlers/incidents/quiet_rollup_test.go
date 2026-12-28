package incidents_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
)

// A listed incident is never rolled up under a quiet one: the parent escalates
// to nobody, so the outage of the child would page nobody (spec 2026-12-27-01).
// Every other pair rolls up as before, whichever of the two fails first.
func TestQuietIncident_Rollup(t *testing.T) {
	t.Parallel()

	for _, tcase := range []struct {
		name                    string
		quietParent, quietChild bool
		wantSuppressed          bool
	}{
		{"both listed", false, false, true},
		{"quiet child", false, true, true},
		{"both quiet", true, true, true},
		{"quiet parent, listed child", true, false, false},
	} {
		for _, parentFirst := range []bool{true, false} {
			name := tcase.name + ", child first"
			if parentFirst {
				name = tcase.name + ", parent first"
			}

			t.Run(name, func(t *testing.T) {
				t.Parallel()

				s := newRollupSetup(t)
				parent := s.checkWith(t, "gateway", func(c *models.Check) { c.QuietIncidents = tcase.quietParent })
				child := s.checkWith(t, "api", func(c *models.Check) { c.QuietIncidents = tcase.quietChild })
				s.hardEdge(t, parent, child)

				first, second := child, parent
				if parentFirst {
					first, second = parent, child
				}

				s.fail(t, first)
				s.clk.Advance(time.Minute)
				s.fail(t, second)

				require.Equal(t, tcase.wantSuppressed, s.activeIncident(t, child).PagingSuppressed)
			})
		}
	}
}

func TestListIncidents_QuietFilter(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	r := require.New(t)

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	t.Cleanup(func() { _ = dbSvc.Close() })
	r.NoError(dbSvc.Initialize(ctx))

	org := models.NewOrganization("list-quiet-org", "")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	uids := map[bool]string{}

	for _, quiet := range []bool{true, false} {
		slug := map[bool]string{true: "quiet", false: "listed"}[quiet]
		check := models.NewCheck(org.UID, slug, "http")
		r.NoError(dbSvc.CreateCheck(ctx, check))

		incident := models.NewIncident(org.UID, check.UID, time.Now().Add(-time.Minute), slug+" is down")
		incident.Quiet = quiet
		r.NoError(dbSvc.CreateIncident(ctx, incident))

		uids[quiet] = incident.UID
	}

	router := newListByKindRouter(dbSvc)

	for _, tcase := range []struct {
		query    string
		wantCode int
		want     []string
	}{
		{"", http.StatusOK, []string{uids[false]}},
		{"quiet=exclude", http.StatusOK, []string{uids[false]}},
		{"quiet=include", http.StatusOK, sortedUIDs(uids[true], uids[false])},
		{"quiet=only", http.StatusOK, []string{uids[true]}},
		{"quiet=true", http.StatusBadRequest, nil},
	} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/orgs/"+org.Slug+"/incidents?"+tcase.query, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		r.Equal(tcase.wantCode, rec.Code, tcase.query)

		var body struct {
			Code string `json:"code"`
			Data []struct {
				UID   string `json:"uid"`
				Quiet bool   `json:"quiet"`
			} `json:"data"`
		}
		r.NoError(json.Unmarshal(rec.Body.Bytes(), &body))

		if tcase.wantCode != http.StatusOK {
			r.Equal("VALIDATION_ERROR", body.Code)

			continue
		}

		got := make([]string, len(body.Data))
		for i, incident := range body.Data {
			got[i] = incident.UID
			r.Equal(incident.UID == uids[true], incident.Quiet)
		}

		r.Equal(tcase.want, sortedUIDs(got...), tcase.query)
	}
}
