package statussubscribers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestReceives is the meaning table of component_uids (spec 2027-01-01-07)
// against a message with and without components.
func TestReceives(t *testing.T) {
	t.Parallel()

	about := []string{"api", "web"}

	tests := map[string]struct {
		scope      models.SubscriberScope
		follows    []string
		components []string
		want       bool
	}{
		"whole page, general message":              {models.SubscriberScopePage, nil, nil, true},
		"whole page, component message":            {models.SubscriberScopePage, nil, about, true},
		"one of the components":                    {models.SubscriberScopePage, []string{"db", "web"}, about, true},
		"other components":                         {models.SubscriberScopePage, []string{"db"}, about, false},
		"other components, general message":        {models.SubscriberScopePage, []string{"db"}, nil, true},
		"nothing, component message":               {models.SubscriberScopePage, []string{}, about, false},
		"nothing, general message":                 {models.SubscriberScopePage, []string{}, nil, true},
		"deleted components, component message":    {models.SubscriberScopePage, []string{"gone"}, about, false},
		"deleted components, general message":      {models.SubscriberScopePage, []string{"gone"}, []string{}, true},
		"incident subscription, component message": {models.SubscriberScopeIncident, nil, about, true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sub := &models.StatusPageSubscriber{Scope: tc.scope, ComponentUIDs: tc.follows}
			require.Equal(t, tc.want, receives(sub, tc.components))
		})
	}
}

func TestLiveComponentsNeverTurnsIntoTheWholePage(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	page := []*db.StatusPageComponent{{UID: "a"}, {UID: "b"}}

	r.Nil(liveComponents(nil, page))
	r.Equal([]string{}, liveComponents([]string{}, page))
	r.Equal([]string{}, liveComponents([]string{"gone"}, page))
	r.Equal([]string{"a", "b"}, liveComponents([]string{"b", "gone", "a", "b"}, page))
}

func TestMaskEmail(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	r.Equal("a***@acme.com", maskEmail("alice@acme.com"))
	r.Equal("é***@acme.com", maskEmail("élodie@acme.com"))
	r.Equal("***", maskEmail("@acme.com"))
	r.Equal("***", maskEmail(""))
}
