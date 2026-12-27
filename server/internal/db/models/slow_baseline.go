package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// SlowBaselineRegion is what the degraded evaluator knows about one region's
// usual response time (spec 2026-12-26-04).
type SlowBaselineRegion struct {
	// UsualMs is the median response time over the look-back, in milliseconds.
	UsualMs int `json:"usualMs"`
	// Samples is how many successful probes that median stands on.
	Samples int `json:"samples"`
}

// SlowBaseline is a check's usual response time per region, keyed by region
// ("" for probes without one). A region with too few samples is absent.
type SlowBaseline map[string]SlowBaselineRegion

// Value implements driver.Valuer. nil (never computed) is NULL; an empty map
// (computed, still learning) is "{}".
func (b SlowBaseline) Value() (driver.Value, error) {
	if b == nil {
		return nil, nil //nolint:nilnil // NULL is the "never computed" state
	}

	data, err := json.Marshal(b)
	if err != nil {
		return nil, fmt.Errorf("marshal slow baseline: %w", err)
	}

	return string(data), nil
}

// Scan implements sql.Scanner.
func (b *SlowBaseline) Scan(value any) error {
	*b = nil

	var data []byte

	switch typed := value.(type) {
	case []byte:
		data = typed
	case string:
		data = []byte(typed)
	}

	if len(data) == 0 {
		return nil
	}

	if err := json.Unmarshal(data, b); err != nil {
		return fmt.Errorf("unmarshal slow baseline: %w", err)
	}

	return nil
}
