package agentws_test

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/agentws"
)

const logConnectionRefused = "agent connection refused"

func newRefusalEnv(t *testing.T) (*env, *logRecorder, *testClock) {
	t.Helper()

	logs := &logRecorder{}
	clock := &testClock{now: time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)}

	e := newEnvConfigured(t, nil, func(h *agentws.Handler) {
		h.SetLogger(slog.New(logs))
		h.SetRefusalClock(clock.Now)
	})

	return e, logs, clock
}

// refuse dials with headers and requires the given refusal status.
func (e *env) refuse(headers http.Header, wantStatus int) {
	e.t.Helper()

	_, status, err := e.dial(headers)
	require.Error(e.t, err)
	require.Equal(e.t, wantStatus, status)
}

// TestRefusedReconnectIsLoggedOnceThenRarely: an agent that was revoked dials
// forever. The log names it and the reason at once, then once per interval with
// the count of the refusals in between; the accepted reconnect before it is the
// control that an accepted agent logs no refusal.
func TestRefusedReconnectIsLoggedOnceThenRarely(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	e, logs, clock := newRefusalEnv(t)

	conn, keys, enrolled := e.enroll(e.mintToken(), "dc1-agent")
	_ = conn.Close(websocket.StatusNormalClosure, "bye")

	conn, _, err := e.dial(signedReconnectHeaders(t, keys, enrolled.AgentUID, uuid.NewString()))
	r.NoError(err)

	_ = conn.CloseNow()

	r.Empty(logs.messages(logConnectionRefused))

	_, err = e.dbSvc.DB().NewUpdate().Model((*models.Agent)(nil)).
		Set("status = ?", models.AgentStatusRevoked).Where("uid = ?", enrolled.AgentUID).Exec(t.Context())
	r.NoError(err)

	for range 5 {
		e.refuse(signedReconnectHeaders(t, keys, enrolled.AgentUID, uuid.NewString()), http.StatusForbidden)
	}

	revoked := map[string]string{
		"level": "WARN", "agent": enrolled.AgentUID, "reason": "revoked", "status": "403", "suppressed": "0",
	}
	r.Equal([]map[string]string{revoked}, logs.messages(logConnectionRefused))

	clock.Advance(time.Hour)
	e.refuse(signedReconnectHeaders(t, keys, enrolled.AgentUID, uuid.NewString()), http.StatusForbidden)

	lines := logs.messages(logConnectionRefused)
	r.Len(lines, 2)
	r.Equal("4", lines[1]["suppressed"])
}

// TestRefusedReconnectReasons: each cause of a refusal is named in the log, and
// a value that is not a UUID never reaches it.
func TestRefusedReconnectReasons(t *testing.T) {
	t.Parallel()

	const unknownUID = "00000000-0000-4000-8000-000000000000"

	for _, tc := range []struct {
		name string
		// headers returns the dials to make, all refused with a 401.
		headers    func(t *testing.T, keys *agentcrypto.AgentKeys, agentUID string) []http.Header
		wantReason string
		// wantAgent is the logged UID ("": none, "self": the enrolled agent).
		wantAgent string
	}{
		{
			name: "unknown agent, whatever the spelling of its UID",
			headers: func(t *testing.T, keys *agentcrypto.AgentKeys, _ string) []http.Header {
				t.Helper()

				return []http.Header{
					signedReconnectHeaders(t, keys, unknownUID, "n-1"),
					signedReconnectHeaders(t, keys, "{"+unknownUID+"}", "n-2"),
					signedReconnectHeaders(t, keys, "urn:uuid:"+unknownUID, "n-3"),
				}
			},
			wantReason: "unknown", wantAgent: unknownUID,
		},
		{
			name: "malformed UID",
			headers: func(t *testing.T, keys *agentcrypto.AgentKeys, _ string) []http.Header {
				t.Helper()

				return []http.Header{
					signedReconnectHeaders(t, keys, "not-a-uuid", "n-1"),
					signedReconnectHeaders(t, keys, strings.Repeat("a", 1000), "n-2"),
				}
			},
			wantReason: "malformed",
		},
		{
			name: "missing signature",
			headers: func(_ *testing.T, _ *agentcrypto.AgentKeys, agentUID string) []http.Header {
				return []http.Header{{"X-Sp-Agent-Uid": []string{agentUID}}}
			},
			wantReason: "malformed",
		},
		{
			name: "clock skew",
			headers: func(t *testing.T, keys *agentcrypto.AgentKeys, agentUID string) []http.Header {
				t.Helper()

				headers := signedReconnectHeaders(t, keys, agentUID, "n-1")
				headers.Set("X-Sp-Timestamp", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))

				return []http.Header{headers}
			},
			wantReason: "clock skew", wantAgent: "self",
		},
		{
			name: "bad signature",
			headers: func(t *testing.T, _ *agentcrypto.AgentKeys, agentUID string) []http.Header {
				t.Helper()

				other, err := agentcrypto.GenerateAgentKeys()
				require.NoError(t, err)

				return []http.Header{signedReconnectHeaders(t, other, agentUID, "n-1")}
			},
			wantReason: "bad signature", wantAgent: "self",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			e, logs, _ := newRefusalEnv(t)

			conn, keys, enrolled := e.enroll(e.mintToken(), "dc1-agent")
			_ = conn.Close(websocket.StatusNormalClosure, "bye")

			for _, headers := range tc.headers(t, keys, enrolled.AgentUID) {
				e.refuse(headers, http.StatusUnauthorized)
			}

			wantAgent := tc.wantAgent
			if wantAgent == "self" {
				wantAgent = enrolled.AgentUID
			}

			r.Equal([]map[string]string{{
				"level": "WARN", "agent": wantAgent, "reason": tc.wantReason, "status": "401", "suppressed": "0",
			}}, logs.messages(logConnectionRefused))
		})
	}
}

// TestInventedAgentUIDsDoNotFloodTheLog: the dial is anonymous, so a caller can
// send a new UID each time. The lines are capped, and a real agent refused
// during the flood is still logged.
func TestInventedAgentUIDsDoNotFloodTheLog(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	e, logs, clock := newRefusalEnv(t)

	conn, keys, enrolled := e.enroll(e.mintToken(), "dc1-agent")
	_ = conn.Close(websocket.StatusNormalClosure, "bye")

	const (
		maxLines = 64
		dials    = 200
	)

	for range dials {
		e.refuse(signedReconnectHeaders(t, keys, uuid.NewString(), "n"), http.StatusUnauthorized)
	}

	r.Len(logs.messages(logConnectionRefused), maxLines)

	other, err := agentcrypto.GenerateAgentKeys()
	r.NoError(err)
	e.refuse(signedReconnectHeaders(t, other, enrolled.AgentUID, "n-real"), http.StatusUnauthorized)

	lines := logs.messages(logConnectionRefused)
	r.Len(lines, maxLines+1)
	r.Equal(enrolled.AgentUID, lines[maxLines]["agent"])

	// Once the invented UIDs are forgotten, the next line says how many
	// refusals were not logged.
	clock.Advance(2 * time.Hour)
	e.refuse(signedReconnectHeaders(t, keys, uuid.NewString(), "n"), http.StatusUnauthorized)

	lines = logs.messages(logConnectionRefused)
	r.Len(lines, maxLines+2)
	r.Equal("136", lines[maxLines+1]["suppressed"])
}
