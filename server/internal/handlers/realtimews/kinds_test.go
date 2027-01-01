package realtimews_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/realtime"
)

type subscribeRequest struct {
	Type   string   `json:"type"`
	Entity string   `json:"entity"`
	UID    string   `json:"uid,omitempty"`
	Kinds  []string `json:"kinds,omitempty"`
}

type filteredAckFrame struct {
	Type   string   `json:"type"`
	Entity string   `json:"entity"`
	Kinds  []string `json:"kinds"`
}

// TestServe_KindFilter is what a status display does: it asks for the changes of
// the checks, and a run that changes nothing sends it nothing.
func TestServe_KindFilter(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	fx := newWSFixture(t, wsFixtureOpts{})
	org := fx.seedOrgAndUser(t)
	check := fx.createCheck(t, org)

	conn := fx.dialPreAuth(t, fx.token(t))
	_ = readJSON[helloFrame](t, conn)

	writeJSON(t, conn, subscribeRequest{
		Type: "subscribe", Entity: "checks",
		Kinds: []string{"status_changed", "created", "deleted", "updated", "status_changed"},
	})
	ack := readJSON[filteredAckFrame](t, conn)
	r.Equal("subscribed", ack.Type)
	r.Equal([]string{"created", "deleted", "status_changed", "updated"}, ack.Kinds, "the ack echoes the filter in force")

	frames := newFrameReader(t, conn)

	fx.pub.PublishImmediate(t.Context(), org.UID, check.UID, realtime.KindResultAdded)
	frames.expectNoMessage(t, 300*time.Millisecond)

	fx.pub.PublishImmediate(t.Context(), org.UID, check.UID, realtime.KindCheckStatusChanged)

	var update updateFrame
	frames.nextJSON(t, &update)
	r.Equal(updateFrame{Type: "update", Entity: "checks", Kinds: []string{"status_changed"}}, update)
}

// TestServe_ResultKinds: a subscription gets a result under the name it asked
// for, the deprecated one included.
func TestServe_ResultKinds(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"result_added", "results"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			fx := newWSFixture(t, wsFixtureOpts{})
			org := fx.seedOrgAndUser(t)
			check := fx.createCheck(t, org)

			conn := fx.dialPreAuth(t, fx.token(t))
			_ = readJSON[helloFrame](t, conn)

			writeJSON(t, conn, subscribeRequest{Type: "subscribe", Entity: "checks", Kinds: []string{kind}})
			r.Equal([]string{kind}, readJSON[filteredAckFrame](t, conn).Kinds)

			fx.pub.PublishImmediate(t.Context(), org.UID, check.UID, realtime.KindResultAdded)
			r.Equal([]string{kind}, readJSON[updateFrame](t, conn).Kinds)
		})
	}
}

// TestServe_InvalidKindFilter: the subscribe is refused as a whole, and the
// socket stays open for a correct one.
func TestServe_InvalidKindFilter(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	fx := newWSFixture(t, wsFixtureOpts{})
	org := fx.seedOrgAndUser(t)

	conn := fx.dialPreAuth(t, fx.token(t))
	_ = readJSON[helloFrame](t, conn)

	for _, request := range []subscribeRequest{
		{Type: "subscribe", Entity: "checks", Kinds: []string{"status_changed", "statuses"}},
		{Type: "subscribe", Entity: "checks", Kinds: []string{"checks"}},
		{Type: "subscribe", Entity: "incidents", Kinds: []string{"status_changed"}},
	} {
		writeJSON(t, conn, request)
		refused := readJSON[errorFrame](t, conn)
		r.Equal("error", refused.Type)
		r.Equal("VALIDATION_ERROR", refused.Code)
		r.Equal(request.Entity, refused.Entity)
	}

	writeJSON(t, conn, subscribeRequest{Type: "subscribe", Entity: "checks"})
	ack := readJSON[filteredAckFrame](t, conn)
	r.Equal("subscribed", ack.Type)
	r.Nil(ack.Kinds)

	fx.pub.PublishImmediate(t.Context(), org.UID, "", realtime.KindCheckCreated)
	r.Equal([]string{"checks"}, readJSON[updateFrame](t, conn).Kinds, "no filter: the kinds of before")
}
