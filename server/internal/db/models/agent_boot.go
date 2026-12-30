package models

import (
	"time"

	"github.com/uptrace/bun"
)

// AgentBoot is one process seen under an agent's identity (spec 2026-12-30-01).
// Its timestamps come from the database's clock, so that rows written through
// different server replicas compare. See package agentboots.
type AgentBoot struct {
	bun.BaseModel `bun:"table:agent_boots,alias:boot"`

	AgentUID string `bun:"agent_uid,pk"`
	// BootID is the random ID the agent process sends on enroll and reconnect.
	BootID      string    `bun:"boot_id,pk"`
	FirstSeenAt time.Time `bun:"first_seen_at,notnull"`
	LastSeenAt  time.Time `bun:"last_seen_at,notnull"`
	// ConnID is the open connection of the process, nil when it has none. It
	// survives a server crash and a power cut on the agent's side: it is not
	// proof of life.
	ConnID *string `bun:"conn_id"`
}
