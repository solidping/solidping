package realtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/notifier"
)

// TestSubscriber_KindFilter: a filtered scope takes the kinds it asked for and
// nothing else, an unfiltered one what clients received before filters existed.
func TestSubscriber_KindFilter(t *testing.T) {
	t.Parallel()

	checksScope := Scope{Entity: EntityChecks}
	checkScope := Scope{Entity: EntityCheck, UID: "check-1"}
	changes := []Kind{KindCheckCreated, KindCheckDeleted, KindCheckConfig, KindCheckStatus}

	tests := []struct {
		name   string
		scope  Scope
		filter []Kind
		hint   []Kind
		want   []Kind
	}{
		{"unfiltered, result", checksScope, nil, []Kind{KindResults}, []Kind{KindResults}},
		{"unfiltered, status", checksScope, nil, []Kind{KindChecks, KindCheckStatus}, []Kind{KindChecks}},
		{"unfiltered, created", checkScope, nil, []Kind{KindChecks, KindCheckCreated}, []Kind{KindChecks}},
		{"changes, result", checksScope, changes, []Kind{KindResults}, nil},
		{
			"changes, status among results", checksScope, changes,
			[]Kind{KindChecks, KindCheckStatus, KindResults},
			[]Kind{KindCheckStatus},
		},
		{"changes, deleted", checksScope, changes, []Kind{KindChecks, KindCheckDeleted}, []Kind{KindCheckDeleted}},
		{"status only, config", checksScope, []Kind{KindCheckStatus}, []Kind{KindChecks, KindCheckConfig}, nil},
		{"changes, incident", checksScope, changes, []Kind{KindIncidents}, nil},
		{
			"results only", checksScope,
			[]Kind{KindResults},
			[]Kind{KindResults, KindChecks, KindCheckStatus},
			[]Kind{KindResults},
		},
		{"one check, status", checkScope, changes, []Kind{KindChecks, KindCheckStatus}, []Kind{KindCheckStatus}},
		{
			"one check, incidents", checkScope,
			[]Kind{KindIncidents},
			[]Kind{KindIncidents, KindResults},
			[]Kind{KindIncidents},
		},
		{
			"hint of an older replica", checksScope, changes,
			[]Kind{KindChecks},
			[]Kind{KindCheckConfig, KindCheckStatus},
		},
		{"hint of an older replica, unfiltered", checksScope, nil, []Kind{KindChecks}, []Kind{KindChecks}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			hub := NewHub(notifier.NewLocalEventNotifier(), 0, nil)
			defer hub.Close()

			sub, err := hub.Subscribe("org-a")
			r.NoError(err)
			r.NoError(sub.AddScope(tt.scope, tt.filter...))

			payload, err := EncodeHint("org-a", kindSet(tt.hint), map[string]struct{}{"check-1": {}})
			r.NoError(err)
			hub.dispatch(payload)

			updates, _, _ := sub.Take()
			if tt.want == nil {
				r.Empty(updates)

				return
			}

			r.Equal([]ScopedUpdate{{Scope: tt.scope, Kinds: tt.want}}, updates)
		})
	}
}

// TestSubscriber_LastFilterWins: subscribing again replaces the filter, and does
// not count as another subscription.
func TestSubscriber_LastFilterWins(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	hub := NewHubWithSubscriptionCap(notifier.NewLocalEventNotifier(), 0, 1, nil)
	defer hub.Close()

	sub, err := hub.Subscribe("org-a")
	r.NoError(err)

	scope := Scope{Entity: EntityChecks}
	hint := `{"org":"org-a","kinds":["results"],"checkUids":["check-1"]}`

	r.NoError(sub.AddScope(scope, KindCheckStatus))
	hub.dispatch(hint)
	updates, _, _ := sub.Take()
	r.Empty(updates)

	r.NoError(sub.AddScope(scope))
	hub.dispatch(hint)
	updates, _, _ = sub.Take()
	r.Len(updates, 1)
	r.Equal(1, sub.ScopeCount())
}

func TestScope_CanFilter(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	checks, check := Scope{Entity: EntityChecks}, Scope{Entity: EntityCheck, UID: "check-1"}

	r.True(checks.CanFilter(KindResults))
	r.True(checks.CanFilter(KindCheckCreated))
	r.False(checks.CanFilter(KindIncidents))
	r.False(checks.CanFilter(KindChecks), "it only stands for the precise kinds")
	r.False(checks.CanFilter("statuses"))
	r.True(check.CanFilter(KindIncidents))
	r.False(check.CanFilter(KindJobs))
	r.True(Scope{Entity: EntityIncidents}.CanFilter(KindIncidents))
}

// TestPublisher_PreciseKindsBringTheLegacyOne: replicas and clients that only
// know `checks` still hear about every check change.
func TestPublisher_PreciseKindsBringTheLegacyOne(t *testing.T) {
	t.Parallel()

	for _, kind := range []Kind{KindCheckCreated, KindCheckDeleted, KindCheckConfig, KindCheckStatus} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			bus := notifier.NewLocalEventNotifier()
			capture := newHintCapture(t, bus)
			pub := NewPublisher(t.Context(), bus, time.Hour, nil)
			t.Cleanup(pub.Close)

			pub.Publish(t.Context(), "org-a", "check-1", kind)

			r.Eventually(func() bool { return capture.count() == 1 }, 2*time.Second, 5*time.Millisecond)

			hint, err := DecodeHint(capture.snapshot()[0])
			r.NoError(err)
			r.ElementsMatch([]string{string(KindChecks), string(kind)}, hint.Kinds)
		})
	}
}
