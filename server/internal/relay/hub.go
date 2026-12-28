package relay

import (
	"errors"
	"sync"
)

// ErrReplaced ends the streams of a relay that came back on another connection
// before the end of the previous one was noticed.
var ErrReplaced = &Error{Reason: ReasonOffline, Text: "it reconnected"}

// ErrNotHere means that this server does not hold the connection of the relay.
var ErrNotHere = errors.New("the relay is not connected to this server")

// Hub holds the relays connected to this server. A nil Hub has none.
type Hub struct {
	mu     sync.RWMutex
	relays map[string]connected
}

type connected struct {
	orgUID string
	mux    *Mux
}

// NewHub creates an empty hub.
func NewHub() *Hub {
	return &Hub{relays: map[string]connected{}}
}

// Add registers the connection of an agent, in place of its previous one.
func (h *Hub) Add(orgUID, agentUID string, mux *Mux) {
	h.mu.Lock()
	previous := h.relays[agentUID].mux
	h.relays[agentUID] = connected{orgUID: orgUID, mux: mux}
	h.mu.Unlock()

	if previous != nil && previous != mux {
		previous.Close(ErrReplaced)
	}
}

// Remove forgets a connection, unless the agent has another one already.
func (h *Hub) Remove(agentUID string, mux *Mux) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.relays[agentUID].mux == mux {
		delete(h.relays, agentUID)
	}
}

// Get returns the connection of an agent of this organization, nil when this
// server does not hold it.
func (h *Hub) Get(orgUID, agentUID string) *Mux {
	if h == nil {
		return nil
	}

	h.mu.RLock()
	defer h.mu.RUnlock()

	if found := h.relays[agentUID]; found.orgUID == orgUID {
		return found.mux
	}

	return nil
}
