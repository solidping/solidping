package heartbeat_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

func (s *heartbeatHandlerSetup) setScript(t *testing.T, script string, inverted bool) {
	t.Helper()

	config := models.JSONMap{"token": testToken, checkerdef.ResultScriptConfigKey: script}
	require.NoError(t, s.dbSvc.UpdateCheck(t.Context(), s.check.UID,
		&models.CheckUpdate{Config: &config, Inverted: &inverted}))
}

func (s *heartbeatHandlerSetup) post(t *testing.T, query, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, s.url()+query, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)

	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)

	return rec
}

// The script judges the data sent with the beat (spec 2026-12-29-01).
func TestHeartbeatResultScript(t *testing.T) {
	t.Parallel()

	const script = `return { status: value.rows > 0 ? "up" : "down",
		output: { message: value.rows + " rows" }, metrics: { rows: value.rows } };`

	tests := []struct {
		name        string
		query       string
		body        string
		inverted    bool
		wantStatus  models.ResultStatus
		wantMessage string
		notRun      bool
	}{
		{name: "good value", body: `{"rows":3}`, wantStatus: models.ResultStatusUp, wantMessage: "Heartbeat received"},
		{name: "bad value", body: `{"rows":0}`, wantStatus: models.ResultStatusDown, wantMessage: "0 rows"},
		{name: "no value", body: ``, wantStatus: models.ResultStatusError, wantMessage: ""},
		{
			name: "inverted after the script", body: `{"rows":0}`, inverted: true,
			wantStatus: models.ResultStatusUp, wantMessage: "0 rows",
		},
		{
			name: "a failure beat is not judged", query: "?status=down", body: `{"rows":3}`,
			wantStatus: models.ResultStatusDown, notRun: true,
		},
		{
			name: "a start beat is not judged", query: "?status=running", body: `{"rows":0}`,
			wantStatus: models.ResultStatusRunning, notRun: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			s := newHeartbeatHandlerSetup(t)
			s.setScript(t, script, tt.inverted)

			rec := s.post(t, tt.query, tt.body)
			r.Equal(http.StatusOK, rec.Code, rec.Body.String())

			row := s.lastResult(t)
			r.Equal(int(tt.wantStatus), *row.Status, "output: %v", row.Output)

			if tt.wantMessage != "" {
				r.Equal(tt.wantMessage, row.Output["message"])
			}

			_, ran := row.Output[checkerdef.OutputKeyResultScript]
			r.Equal(!tt.notRun, ran)
		})
	}
}

// A sender that beats faster than the scripts may run is told so, and the beat
// is not recorded as good.
func TestHeartbeatResultScriptRateLimit(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := newHeartbeatHandlerSetup(t)
	s.setScript(t, `return true;`, false)

	r.Equal(http.StatusOK, s.post(t, "", `{}`).Code)

	// Not by posting: under the race detector a post takes longer than the
	// second that gives one beat back.
	s.svc.UseUpScriptBeats(s.check.UID, time.Now().Add(time.Hour))

	limited := s.post(t, "", `{}`)
	r.Equal(http.StatusTooManyRequests, limited.Code, limited.Body.String())
}

// The scripts of one organization that never end do not cost another one its
// beats.
//
//nolint:paralleltest // floods the slots of the process
func TestHeartbeatResultScriptOtherOrganizationFloods(t *testing.T) {
	r := require.New(t)

	flooder := newHeartbeatHandlerSetup(t)
	flooder.setScript(t, `while (true) {}`, false)

	victim := newHeartbeatHandlerSetup(t)
	victim.setScript(t, `return { metrics: { rows: value.rows } };`, false)

	ctx, stop := context.WithCancel(t.Context())
	refused := make(chan struct{}, 30)

	var flood sync.WaitGroup

	defer flood.Wait()
	defer stop()

	// The burst a check may send.
	for range 30 {
		flood.Go(func() {
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, flooder.url(), strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+testToken)

			rec := httptest.NewRecorder()
			flooder.router.ServeHTTP(rec, req)

			if rec.Code == http.StatusServiceUnavailable {
				refused <- struct{}{}
			}
		})
	}

	// A refused beat means that the organization's queue is full.
	select {
	case <-refused:
	case <-time.After(2 * time.Second):
	}

	started := time.Now()
	rec := victim.post(t, "", `{"rows":3}`)
	r.Equal(http.StatusOK, rec.Code, rec.Body.String())
	r.Less(time.Since(started), 3*time.Second)

	row := victim.lastResult(t)
	r.Equal(int(models.ResultStatusUp), *row.Status, "output: %v", row.Output)
	r.EqualValues(3, row.Metrics["rows"])
}
