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
	changes := []Kind{KindCheckCreated, KindCheckDeleted, KindCheckUpdated, KindCheckStatusChanged}

	tests := []struct {
		name   string
		scope  Scope
		filter []Kind
		hint   []Kind
		want   []Kind
	}{
		{"unfiltered, result", checksScope, nil, []Kind{KindResults, KindResultAdded}, []Kind{KindResults}},
		{"unfiltered, status", checksScope, nil, []Kind{KindChecks, KindCheckStatusChanged}, []Kind{KindChecks}},
		{"unfiltered, created", checkScope, nil, []Kind{KindChecks, KindCheckCreated}, []Kind{KindChecks}},
		{"changes, result", checksScope, changes, []Kind{KindResults, KindResultAdded}, nil},
		{
			"changes, status among results", checksScope, changes,
			[]Kind{KindChecks, KindCheckStatusChanged, KindResults},
			[]Kind{KindCheckStatusChanged},
		},
		{"changes, deleted", checksScope, changes, []Kind{KindChecks, KindCheckDeleted}, []Kind{KindCheckDeleted}},
		{"status only, config", checksScope, []Kind{KindCheckStatusChanged}, []Kind{KindChecks, KindCheckUpdated}, nil},
		{"changes, incident", checksScope, changes, []Kind{KindIncidents}, nil},
		{
			"result_added only", checksScope,
			[]Kind{KindResultAdded},
			[]Kind{KindResults, KindResultAdded, KindChecks, KindCheckStatusChanged},
			[]Kind{KindResultAdded},
		},
		{
			"results, deprecated", checksScope,
			[]Kind{KindResults},
			[]Kind{KindResults, KindResultAdded, KindChecks, KindCheckStatusChanged},
			[]Kind{KindResults},
		},
		{
			"both names", checkScope,
			[]Kind{KindResults, KindResultAdded},
			[]Kind{KindResults, KindResultAdded},
			[]Kind{KindResultAdded, KindResults},
		},
		{
			"one check, status", checkScope, changes,
			[]Kind{KindChecks, KindCheckStatusChanged},
			[]Kind{KindCheckStatusChanged},
		},
		{
			"one check, incidents", checkScope,
			[]Kind{KindIncidents},
			[]Kind{KindIncidents, KindResults},
			[]Kind{KindIncidents},
		},
		{
			"hint of an older replica", checksScope, changes,
			[]Kind{KindChecks},
			[]Kind{KindCheckStatusChanged, KindCheckUpdated},
		},
		{
			"result of an older replica", checksScope,
			[]Kind{KindResultAdded},
			[]Kind{KindResults},
			[]Kind{KindResultAdded},
		},
		{"result of an older replica, changes", checksScope, changes, []Kind{KindResults}, nil},
		{"result of an older replica, unfiltered", checksScope, nil, []Kind{KindResults}, []Kind{KindResults}},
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

	r.NoError(sub.AddScope(scope, KindCheckStatusChanged))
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

	r.True(checks.CanFilter(KindResultAdded))
	r.True(checks.CanFilter(KindResults), "deprecated, still accepted")
	r.True(checks.CanFilter(KindCheckCreated))
	r.False(checks.CanFilter(KindIncidents))
	r.False(checks.CanFilter(KindChecks), "it only stands for the precise kinds")
	r.False(checks.CanFilter("statuses"))
	r.True(check.CanFilter(KindIncidents))
	r.False(check.CanFilter(KindJobs))
	r.True(Scope{Entity: EntityIncidents}.CanFilter(KindIncidents))
}

// TestPublisher_PreciseKindsBringTheLegacyOne: replicas and clients that only
// know `checks` and `results` still hear about every change.
func TestPublisher_PreciseKindsBringTheLegacyOne(t *testing.T) {
	t.Parallel()

	for kind, legacy := range map[Kind]Kind{
		KindCheckCreated:       KindChecks,
		KindCheckUpdated:       KindChecks,
		KindCheckDeleted:       KindChecks,
		KindCheckStatusChanged: KindChecks,
		KindResultAdded:        KindResults,
	} {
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
			r.ElementsMatch([]string{string(legacy), string(kind)}, hint.Kinds)
		})
	}
}
