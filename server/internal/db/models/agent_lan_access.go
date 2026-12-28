package models

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrAgentLANAccessScanType is returned when scanning a value of another type
// than text or JSON into an AgentLANAccess.
var ErrAgentLANAccessScanType = errors.New("unsupported type for AgentLANAccess")

// AgentLANAccess is which networks the checks of an agent may reach, as
// it reported it (spec 2026-12-27-04), stored as one JSON column
// (workers.agent_lan_access). Informational: nothing sends it back to an agent.
type AgentLANAccess struct {
	// Mode is all, list or default-all: unrestricted without anybody
	// having chosen it.
	Mode string `json:"mode"`
	// Networks is the complete list, "list" only: public, private, and
	// networks in CIDR notation.
	Networks []string `json:"networks"`
}

// Value implements the driver.Valuer interface for database storage. A nil
// column never reaches it: the field is nullzero.
func (a *AgentLANAccess) Value() (driver.Value, error) {
	data, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal AgentLANAccess: %w", err)
	}

	return string(data), nil
}

// Scan implements the sql.Scanner interface for database retrieval.
func (a *AgentLANAccess) Scan(value any) error {
	var data []byte

	switch raw := value.(type) {
	case nil:
		*a = AgentLANAccess{}

		return nil
	case []byte:
		data = raw
	case string:
		data = []byte(raw)
	default:
		return fmt.Errorf("%w: %T", ErrAgentLANAccessScanType, value)
	}

	if err := json.Unmarshal(data, a); err != nil {
		return fmt.Errorf("failed to unmarshal AgentLANAccess: %w", err)
	}

	return nil
}
