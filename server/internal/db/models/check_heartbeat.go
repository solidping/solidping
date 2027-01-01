package models

import (
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// HeartbeatSettings is when a heartbeat is expected (spec 2027-01-01-07).
type HeartbeatSettings struct {
	// CronExpression is when the job runs, and CronTimezone its IANA timezone:
	// both set, or both nil for a check that follows its period. With a cron,
	// the period is the longest gap between two occurrences.
	CronExpression *string `bun:"cron_expression"`
	CronTimezone   *string `bun:"cron_timezone"`
	// GraceSeconds is the accepted delay. Nil: none, and the signal is
	// evaluated once per period.
	GraceSeconds *int `bun:"grace_seconds"`
	// MaxRunSeconds is how long a started run may last. Nil: 2 periods, or with
	// a cron the next occurrence plus the grace.
	MaxRunSeconds *int `bun:"max_run_seconds"`
}

// ByDeadline reports whether the signal is awaited until a deadline instead of
// being evaluated once per period.
func (s *HeartbeatSettings) ByDeadline() bool {
	return s.CronExpression != nil || s.GraceSeconds != nil
}

// SameSchedule reports whether both await the same occurrences.
func (s *HeartbeatSettings) SameSchedule(other *HeartbeatSettings) bool {
	return equalPtr(s.CronExpression, other.CronExpression) &&
		equalPtr(s.CronTimezone, other.CronTimezone) &&
		equalPtr(s.GraceSeconds, other.GraceSeconds)
}

// Equal reports whether both are the same settings.
func (s *HeartbeatSettings) Equal(other *HeartbeatSettings) bool {
	return s.SameSchedule(other) && equalPtr(s.MaxRunSeconds, other.MaxRunSeconds)
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}

	return *a == *b
}

// HeartbeatState is what the server knows of a passive check now. It is never
// exported, versioned or copied.
type HeartbeatState struct {
	// ExpectedAt is the awaited occurrence of the cron. Nil without one, or
	// until the next evaluation computes it.
	ExpectedAt *time.Time `bun:"expected_at"`
	// LastBeatAt is the time of the last inbound signal: the start of the run
	// when LastBeatStatus is running.
	LastBeatAt *time.Time `bun:"last_beat_at"`
	// LastBeatStatus is the status of that signal, before inversion. A running
	// one becomes a timeout once its run has lasted too long.
	LastBeatStatus *int `bun:"last_beat_status"`
}

// HeartbeatUpdate writes the settings of a heartbeat, all of them, with the
// occurrence awaited from now on.
type HeartbeatUpdate struct {
	HeartbeatSettings
	// ExpectedAt replaces checks.expected_at when Reschedule is set.
	ExpectedAt *time.Time
	Reschedule bool
}

// HeartbeatByDeadline reports whether the check is a heartbeat evaluated by
// deadline: a cron, or a grace time.
func (c *Check) HeartbeatByDeadline() bool {
	return checkerdef.CheckType(c.Type) == checkerdef.CheckTypeHeartbeat && c.ByDeadline()
}

// heartbeatAllowance is how long a healthy heartbeat may stay without a result
// on top of the usual threshold: a run in progress writes none, and a late
// signal is only reported at the end of the grace.
func (c *Check) heartbeatAllowance() time.Duration {
	var seconds int

	for _, value := range []*int{c.GraceSeconds, c.MaxRunSeconds} {
		if value != nil {
			seconds += *value
		}
	}

	return time.Duration(seconds) * time.Second
}

// BeatIsOld reports whether a signal is older than the last one recorded.
func (s *HeartbeatState) BeatIsOld(signalAt time.Time) bool {
	return s.LastBeatAt != nil && signalAt.Before(*s.LastBeatAt)
}
