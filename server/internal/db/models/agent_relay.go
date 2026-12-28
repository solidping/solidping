package models

import (
	"fmt"
	"slices"
)

// CapabilityRelay is the capability of an agent that opens connections for
// checks that run on a server (package relay). The server sends binary messages
// to no other agent.
const CapabilityRelay = "relay"

const (
	// maxRelayAddresses and maxRelayAddressText bound the list of an agent.
	maxRelayAddresses   = 64
	maxRelayAddressText = 280
	// maxRelayStreams is the most connections an agent may announce, and
	// defaultRelayStreams is for one that announces none.
	maxRelayStreams     = 64
	defaultRelayStreams = 6
)

// AgentRelay is what an agent relays connections to. The list is the agent's
// own: it is edited on the agent, applied by the agent, and only shown here.
type AgentRelay struct {
	// Allow are the addresses, networks and names it accepts, as they were typed
	// (`192.168.1.0/24:5432`).
	Allow []string `json:"allow"`
	// MaxStreams is how many connections it opens at the same time.
	MaxStreams int `json:"maxStreams,omitempty"`
}

// Streams is how many connections to open through the agent at the same time.
func (r *AgentRelay) Streams() int {
	if r == nil || r.MaxStreams <= 0 {
		return defaultRelayStreams
	}

	return r.MaxStreams
}

// Addresses is the list, empty when the agent relays nothing.
func (r *AgentRelay) Addresses() []string {
	if r == nil || r.Allow == nil {
		return []string{}
	}

	return r.Allow
}

// Equal reports whether both accept the same addresses.
func (r *AgentRelay) Equal(other *AgentRelay) bool {
	return slices.Equal(r.Addresses(), other.Addresses())
}

func (r *AgentRelay) validate() error {
	if r == nil {
		return nil
	}

	if len(r.Allow) > maxRelayAddresses || r.MaxStreams < 0 || r.MaxStreams > maxRelayStreams {
		return fmt.Errorf("%w: too many relay addresses or streams", ErrInvalidAgentDescription)
	}

	for _, entry := range r.Allow {
		if entry == "" || len(entry) > maxRelayAddressText {
			return fmt.Errorf("%w: relay address empty or too long", ErrInvalidAgentDescription)
		}
	}

	return nil
}
