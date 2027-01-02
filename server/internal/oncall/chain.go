package oncall

import (
	"context"
	"errors"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// OutsideHoursError means that nobody is on call because of the hours: every
// schedule of the chain is closed. It is an answer, and NextActiveAt is when
// one of them opens.
type OutsideHoursError struct {
	NextActiveAt time.Time
}

func (e *OutsideHoursError) Error() string {
	return "outside the on-call hours until " + e.NextActiveAt.UTC().Format(time.RFC3339)
}

// Chain is a schedule followed by the ones that take over outside its hours.
type Chain struct {
	Links []*Schedule
	// Missing is set when the last link hands over to a deleted schedule.
	Missing bool
}

// Follow returns a schedule and the ones that take over from it, in order. It
// stops at a schedule it has already seen. lookup answers nil for a schedule that
// does not exist, which the second result reports.
func Follow(
	head *models.OnCallSchedule, lookup func(uid string) (*models.OnCallSchedule, error),
) ([]*models.OnCallSchedule, bool, error) {
	var chain []*models.OnCallSchedule

	seen := map[string]bool{}

	for current := head; !seen[current.UID]; {
		seen[current.UID] = true
		chain = append(chain, current)

		if current.ActiveHours == nil || current.OffHoursScheduleUID == nil {
			return chain, false, nil
		}

		next, err := lookup(*current.OffHoursScheduleUID)
		if err != nil {
			return nil, false, err
		}

		if next == nil {
			return chain, true, nil
		}

		current = next
	}

	return chain, false, nil
}

// At returns who is on call at instant: the first schedule of the chain that is
// inside its hours answers, and the others are not asked. It also returns the
// next instant at which the answer may change (zero: never). It stops with the
// error of ctx when it ends.
func (c *Chain) At(ctx context.Context, instant time.Time) (Answer, time.Time, error) {
	var until, opening time.Time

	for _, link := range c.Links {
		if instant.Before(link.Model.StartAt) {
			return Answer{}, earliest(until, link.Model.StartAt), ErrNotYetActive
		}

		active, change, err := link.activeAt(instant)
		if err != nil {
			return Answer{}, until, err
		}

		until = earliest(until, change)

		if active {
			answer, next, err := link.answerAt(ctx, instant)

			return answer, earliest(until, next), err
		}

		opening = earliest(opening, change)
	}

	if c.Missing {
		return Answer{}, until, ErrScheduleNotFound
	}

	// A wait is only worth it when somebody answers at its end: a schedule
	// without anybody fails now, not at its next opening.
	if _, _, err := c.ahead().At(ctx, opening); err != nil && !isOutsideHours(err) {
		return Answer{}, until, err
	}

	return Answer{}, until, &OutsideHoursError{NextActiveAt: opening}
}

// ahead is a copy of the chain to ask about a later instant, so that the chain
// itself does not have to walk its rotations again from the start.
func (c *Chain) ahead() *Chain {
	links := make([]*Schedule, 0, len(c.Links))

	for _, link := range c.Links {
		ahead := *link
		links = append(links, &ahead)
	}

	return &Chain{Links: links, Missing: c.Missing}
}

func isOutsideHours(err error) bool {
	var outside *OutsideHoursError

	return errors.As(err, &outside)
}

// Slot is a stretch of time with one answer. User is nil when nobody is on call,
// which only a schedule with hours returns.
type Slot struct {
	Answer

	From time.Time
	To   time.Time
}

// Slots cuts [from, until) at each instant where the answer may change: each
// handoff, each start and end of an override, each opening and closing. A handoff
// always cuts, even when the same person follows themself: the iCal event UIDs
// are built from the start of the slots. It stops with the error of ctx when it ends.
func (c *Chain) Slots(ctx context.Context, from, until time.Time) ([]Slot, error) {
	var (
		slots  []Slot
		failed error
		person bool
	)

	withHours := c.Links[0].Model.ActiveHours != nil

	for cursor := from; cursor.Before(until); {
		answer, next, err := c.At(ctx, cursor)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if next.IsZero() || next.After(until) {
			next = until
		}

		if err != nil && !isOutsideHours(err) && failed == nil {
			failed = err
		}

		last := len(slots) - 1

		switch {
		case err == nil:
			person = true
			slots = append(slots, Slot{Answer: answer, From: cursor, To: next})
		case !withHours:
		case last >= 0 && slots[last].User == nil:
			slots[last].To = next
		default:
			slots = append(slots, Slot{From: cursor, To: next})
		}

		cursor = next
	}

	if !person && failed != nil {
		return nil, failed
	}

	return slots, nil
}

// FirstGap returns the first instant of [from, until) at which every schedule of
// the chain is closed. It only looks at the hours.
func FirstGap(chain []*models.OnCallSchedule, from, until time.Time) (time.Time, bool, error) {
	links := make([]*Schedule, 0, len(chain))
	for _, model := range chain {
		links = append(links, &Schedule{Model: model})
	}

	for cursor := from; cursor.Before(until); {
		var closing time.Time

		covered := false

		for _, link := range links {
			active, change, err := link.activeAt(cursor)
			if err != nil {
				return time.Time{}, false, err
			}

			if active {
				covered, closing = true, change

				break
			}
		}

		if !covered {
			return cursor, true, nil
		}

		if closing.IsZero() {
			break
		}

		cursor = closing
	}

	return time.Time{}, false, nil
}
