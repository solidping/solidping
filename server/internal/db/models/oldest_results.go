package models

import "time"

// OldestResultsFilter selects, for ListOldestResultPerCheck, the rows of one
// period type that started before a given time.
type OldestResultsFilter struct {
	OrganizationUID string
	PeriodType      string
	// Before is exclusive: period_start < Before.
	Before time.Time
	// ExcludeStatuses skips rows with one of these statuses. A row with a NULL
	// status is never skipped.
	ExcludeStatuses []int
	// Limit bounds the number of checks returned. Required.
	Limit int
}

// OldestResult locates the oldest matching row of a check.
type OldestResult struct {
	CheckUID    string    `bun:"check_uid"`
	Region      *string   `bun:"region"`
	PeriodStart time.Time `bun:"period_start"`
}

// TierPredicate is the side of the raw/rollup split the period type is on, as
// the operator and literal that follow `period_type`. The indexes of `results`
// are partial on exactly this text, and SQLite only uses one when the query
// restates it.
func (f *OldestResultsFilter) TierPredicate() string {
	if f.PeriodType == PeriodTypeRaw {
		return "= '" + PeriodTypeRaw + "'"
	}

	return "!= '" + PeriodTypeRaw + "'"
}
