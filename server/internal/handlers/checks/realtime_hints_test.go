package checks_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/notifier"
	"github.com/fclairamb/solidping/server/internal/realtime"
)

// changeLog is what a client that follows the changes of the checks receives.
type changeLog struct {
	mu    sync.Mutex
	hints []realtime.Hint
}

func (l *changeLog) take() []realtime.Hint {
	l.mu.Lock()
	defer l.mu.Unlock()

	hints := l.hints
	l.hints = nil

	return hints
}

func followChanges(t *testing.T, svc *checks.Service, flush time.Duration) *changeLog {
	t.Helper()

	bus := notifier.NewLocalEventNotifier()
	log := &changeLog{}
	listener := bus.Listen(realtime.ChannelOrgEvents)

	go func() {
		for payload := range listener {
			if hint, err := realtime.DecodeHint(payload); err == nil {
				log.mu.Lock()
				log.hints = append(log.hints, hint)
				log.mu.Unlock()
			}
		}
	}()

	pub := realtime.NewPublisher(t.Context(), bus, flush, nil)
	t.Cleanup(func() {
		pub.Close()
		_ = bus.Close()
	})
	svc.SetRealtime(pub)

	return log
}

// expect waits for one hint of the kind about the check.
func (l *changeLog) expect(t *testing.T, kind, checkUID, what string) {
	t.Helper()

	require.Eventually(t, func() bool {
		return slices.ContainsFunc(l.take(), func(hint realtime.Hint) bool {
			return slices.Contains(hint.Kinds, kind) && slices.Contains(hint.CheckUids, checkUID)
		})
	}, 2*time.Second, 5*time.Millisecond, "%s must be announced as %q", what, kind)
}

// TestCheckWritesAreAnnounced covers every way a user changes a check.
func TestCheckWritesAreAnnounced(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	svc, _, org := setupTunnelChecksService(t)
	log := followChanges(t, svc, 10*time.Millisecond)

	check, err := svc.CreateCheck(ctx, org.Slug, httpCheckReq())
	r.NoError(err)
	log.expect(t, "created", check.UID, "a new check")

	name, disabled := "Renamed", false
	_, err = svc.UpdateCheck(ctx, org.Slug, check.UID, &checks.UpdateCheckRequest{Name: &name})
	r.NoError(err)
	log.expect(t, "updated", check.UID, "a new name")

	_, err = svc.UpdateCheck(ctx, org.Slug, check.UID, &checks.UpdateCheckRequest{Enabled: &disabled})
	r.NoError(err)
	log.expect(t, "updated", check.UID, "a pause")

	clone, err := svc.CloneCheck(ctx, org.Slug, check.UID, &checks.CloneCheckRequest{})
	r.NoError(err)
	log.expect(t, "created", clone.UID, "a copy")

	r.NoError(svc.DeleteCheck(ctx, org.Slug, check.UID))
	log.expect(t, "deleted", check.UID, "a deletion")

	heartbeat, err := svc.CreateCheck(ctx, org.Slug, checks.CreateCheckRequest{Name: "beat", Type: "heartbeat"})
	r.NoError(err)
	_, err = svc.RotateHeartbeatToken(ctx, org.Slug, heartbeat.UID)
	r.NoError(err)
	log.expect(t, "updated", heartbeat.UID, "a new heartbeat token")
}

// TestBulkWritesAreAnnouncedTogether: a hundred deletions are a few messages.
func TestBulkWritesAreAnnouncedTogether(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	svc, _, org := setupTunnelChecksService(t)

	const count = 20

	uids := make([]string, 0, count)
	for range count {
		check, err := svc.CreateCheck(ctx, org.Slug, httpCheckReq())
		r.NoError(err)
		uids = append(uids, check.UID)
	}

	// Longer than the test: everything after the first message waits for Close.
	bus := notifier.NewLocalEventNotifier()
	listener := bus.Listen(realtime.ChannelOrgEvents)
	pub := realtime.NewPublisher(ctx, bus, time.Hour, nil)
	svc.SetRealtime(pub)

	resp, err := svc.BulkDeleteChecks(ctx, org.Slug, &checks.BulkDeleteChecksRequest{CheckUIDs: uids})
	r.NoError(err)
	r.Len(resp.Deleted, count)
	pub.Close()

	announced := map[string]bool{}

	for range 2 {
		hint, decodeErr := realtime.DecodeHint(<-listener)
		r.NoError(decodeErr)
		r.Equal([]string{"checks", "deleted"}, hint.Kinds)

		for _, uid := range hint.CheckUids {
			announced[uid] = true
		}
	}

	r.Len(announced, count, "two messages carry every deletion")
	r.Empty(listener)
}
