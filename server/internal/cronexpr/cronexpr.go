// Package cronexpr parses standard 5-field cron expressions and lists their
// occurrences in a timezone (spec 2027-01-01-07).
//
// The rules are those of Vixie cron, and of the cron tool of the website: 0 and
// 7 are both Sunday, names (JAN, MON) are accepted, and when both the day of
// month and the day of week are restricted, a day matches if either does.
//
// Around a change of the clocks, a fixed time inside the skipped hour does not
// occur that day, and a fixed time inside the repeated hour occurs once, the
// first time. An expression whose hour field starts with "*" follows real
// hours: it occurs at every instant whose local time matches.
package cronexpr

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrInvalid is wrapped by every parse error.
var ErrInvalid = errors.New("invalid cron expression")

// MaxLength is the longest expression accepted, in bytes.
const MaxLength = 256

const (
	fieldCount  = 5
	hoursPerDay = 24
	minsPerHour = 60
	minsPerDay  = hoursPerDay * minsPerHour
	daysPerWeek = 7

	// clockShift bounds how far the local time may move when the clocks
	// change: two instants further apart than this keep their order on the wall.
	clockShift = 3 * minsPerHour

	// searchDays bounds the search of one occurrence: 29 February is at most 8
	// years away (2096 to 2104).
	searchDays = 9 * 366

	// gapDays is how long the gaps are measured: 28 years, after which the same
	// weekdays fall on the same dates, leap days included, until 2099. The
	// extra year reaches the occurrence that closes the last gap.
	gapDays = 29 * 366
)

// gapStart is a fixed day, so that an expression always has the same gaps.
var gapStart = time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // constant date

// Schedule is a parsed expression.
type Schedule struct {
	// times are the minutes of the day, ascending, each one once.
	times []int
	days  [32]bool
	month [13]bool
	week  [daysPerWeek]bool
	// anyDay and anyWeek are true when the field is "*".
	anyDay, anyWeek bool
	// realHours is true when the hour field starts with "*".
	realHours bool
}

// fieldValues is the set of the values a field accepts, indexed by value. Its
// size does not depend on the text: a repeated item costs nothing. The minute
// field has the highest value of all.
type fieldValues [minsPerHour]bool

func (v *fieldValues) count() int {
	count := 0

	for _, accepted := range v {
		if accepted {
			count++
		}
	}

	return count
}

type fieldSpec struct {
	name     string
	min, max int
	// names are the accepted names, the first one standing for min.
	names []string
}

func fieldSpecs() [fieldCount]fieldSpec {
	return [fieldCount]fieldSpec{
		{name: "minute", min: 0, max: 59},
		{name: "hour", min: 0, max: 23},
		{name: "day of month", min: 1, max: 31},
		{name: "month", min: 1, max: 12, names: []string{
			"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC",
		}},
		{name: "day of week", min: 0, max: 7, names: []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}},
	}
}

func expandAlias(alias string) (string, error) {
	switch strings.ToLower(alias) {
	case "@yearly", "@annually":
		return "0 0 1 1 *", nil
	case "@monthly":
		return "0 0 1 * *", nil
	case "@weekly":
		return "0 0 * * 0", nil
	case "@daily", "@midnight":
		return "0 0 * * *", nil
	case "@hourly":
		return "0 * * * *", nil
	case "@reboot":
		return "", fmt.Errorf("%w: @reboot has no time, it cannot be expected", ErrInvalid)
	default:
		return "", fmt.Errorf("%w: unknown alias %q", ErrInvalid, alias)
	}
}

// Parse reads an expression. Its error names the field that is wrong.
func Parse(expression string) (*Schedule, error) {
	if len(expression) > MaxLength {
		return nil, fmt.Errorf("%w: the expression has %d bytes, the limit is %d", ErrInvalid, len(expression), MaxLength)
	}

	parts := strings.Fields(expression)
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: the expression is empty", ErrInvalid)
	}

	if strings.HasPrefix(parts[0], "@") && len(parts) == 1 {
		expanded, err := expandAlias(parts[0])
		if err != nil {
			return nil, err
		}

		parts = strings.Fields(expanded)
	}

	if len(parts) == fieldCount+1 {
		return nil, fmt.Errorf(
			"%w: expected 5 fields (minute hour day month weekday), found 6: a seconds field is not supported", ErrInvalid)
	}

	if len(parts) != fieldCount {
		return nil, fmt.Errorf(
			"%w: expected 5 fields (minute hour day month weekday), found %d", ErrInvalid, len(parts))
	}

	var values [fieldCount]fieldValues

	specs := fieldSpecs()
	for i := range specs {
		parsed, err := specs[i].parse(parts[i])
		if err != nil {
			return nil, err
		}

		values[i] = *parsed
	}

	return newSchedule(&values, parts)
}

func newSchedule(values *[fieldCount]fieldValues, parts []string) (*Schedule, error) {
	schedule := &Schedule{
		anyDay: isAny(parts[2]), anyWeek: isAny(parts[4]), realHours: strings.HasPrefix(parts[1], "*"),
	}

	minutes, hours := &values[0], &values[1]
	schedule.times = make([]int, 0, minutes.count()*hours.count())

	for hour := range hoursPerDay {
		if !hours[hour] {
			continue
		}

		for minute, accepted := range minutes {
			if accepted {
				schedule.times = append(schedule.times, hour*minsPerHour+minute)
			}
		}
	}

	copy(schedule.days[:], values[2][:])
	copy(schedule.month[:], values[3][:])
	copy(schedule.week[:], values[4][:])
	// 0 and 7 are both Sunday.
	schedule.week[0] = schedule.week[0] || values[4][daysPerWeek]

	if longest, _ := schedule.dayGaps(); longest == 0 {
		return nil, fmt.Errorf(
			"%w: no date matches the day of month and month fields (%q %q)", ErrInvalid, parts[2], parts[3])
	}

	return schedule, nil
}

// isAny reports whether the field accepts everything because it has a "*".
func isAny(text string) bool {
	return slices.ContainsFunc(strings.Split(text, ","), func(part string) bool {
		return part == "*" || part == "*/1"
	})
}

func (f *fieldSpec) errorf(format string, args ...any) error {
	return fmt.Errorf("%w: %s field: %s", ErrInvalid, f.name, fmt.Sprintf(format, args...))
}

func (f *fieldSpec) parse(text string) (*fieldValues, error) {
	var values fieldValues

	for part := range strings.SplitSeq(text, ",") {
		if part == "" {
			return nil, f.errorf("empty item in %q", text)
		}

		first, last, step, err := f.parsePart(part)
		if err != nil {
			return nil, err
		}

		for value := first; value <= last; value += step {
			values[value] = true
		}
	}

	return &values, nil
}

// parsePart reads one item of a list as a range and a step.
func (f *fieldSpec) parsePart(part string) (int, int, int, error) {
	rangeText, stepText, hasStep := strings.Cut(part, "/")
	step := 1

	if hasStep {
		parsed, err := strconv.ParseUint(stepText, 10, 16)
		if err != nil || parsed == 0 {
			return 0, 0, 0, f.errorf("%q is not a valid step", stepText)
		}

		step = int(parsed)
	}

	if rangeText == "*" {
		return f.min, f.max, step, nil
	}

	fromText, toText, isRange := strings.Cut(rangeText, "-")

	first, err := f.parseValue(fromText)
	if err != nil {
		return 0, 0, 0, err
	}

	if !isRange {
		if hasStep {
			// "5/15" means from 5 to the end, every 15.
			return first, f.max, step, nil
		}

		return first, first, step, nil
	}

	last, err := f.parseValue(toText)
	if err != nil {
		return 0, 0, 0, err
	}

	if first > last {
		return 0, 0, 0, f.errorf("the range %q goes backwards", rangeText)
	}

	return first, last, step, nil
}

func (f *fieldSpec) parseValue(text string) (int, error) {
	if index := slices.Index(f.names, strings.ToUpper(text)); index >= 0 {
		return f.min + index, nil
	}

	value, err := strconv.ParseUint(text, 10, 16)

	switch {
	case err != nil && strings.ContainsAny(strings.ToUpper(text), "LW#?"):
		return 0, f.errorf("%q uses L, W, # or ?, which are not supported", text)
	case err != nil:
		return 0, f.errorf("%q is not a valid %s", text, f.name)
	case int(value) < f.min || int(value) > f.max:
		return 0, f.errorf("%d is out of range (%d-%d)", value, f.min, f.max)
	}

	return int(value), nil
}

// matchesDay reports whether the schedule has occurrences on this date.
func (s *Schedule) matchesDay(date time.Time) bool {
	if !s.month[date.Month()] {
		return false
	}

	day, week := s.days[date.Day()], s.week[date.Weekday()]
	if s.anyDay || s.anyWeek {
		return day && week
	}

	return day || week
}

// instants returns when the clocks of loc show this minute of this date: not at
// all in a skipped hour, twice in a repeated one.
func (s *Schedule) instants(date time.Time, minute int, loc *time.Location) []time.Time {
	wall := date.Add(time.Duration(minute) * time.Minute)
	found := make([]time.Time, 0, 2)

	for _, around := range [2]time.Duration{-hoursPerDay * time.Hour, hoursPerDay * time.Hour} {
		_, offset := wall.Add(around).In(loc).Zone()
		instant := wall.Add(-time.Duration(offset) * time.Second).In(loc)

		if onWall(instant).Equal(wall) && !slices.ContainsFunc(found, instant.Equal) {
			found = append(found, instant)
		}
	}

	slices.SortFunc(found, time.Time.Compare)

	if !s.realHours && len(found) > 1 {
		return found[:1]
	}

	return found
}

// onWall is the local time of an instant, written as if it were UTC.
func onWall(instant time.Time) time.Time {
	year, month, day := instant.Date()

	return time.Date(year, month, day,
		instant.Hour(), instant.Minute(), instant.Second(), instant.Nanosecond(), time.UTC)
}

// search looks for the occurrence nearest to an instant, before or after it
// (direction -1 or 1), the instant itself excluded. Zero when there is none.
func (s *Schedule) search(from time.Time, loc *time.Location, direction int) time.Time {
	wall := onWall(from.In(loc))
	date := wall.Truncate(hoursPerDay * time.Hour)
	// The day before the local date may hold a repeated hour that is still to
	// come, when the clocks go back over midnight.
	date = date.AddDate(0, 0, -direction)

	var best time.Time

	for day := 0; day < searchDays && best.IsZero(); day++ {
		if s.matchesDay(date) {
			best = s.searchDay(date, from, loc, direction)
		}

		date = date.AddDate(0, 0, direction)
	}

	return best
}

func (s *Schedule) searchDay(date, from time.Time, loc *time.Location, direction int) time.Time {
	fromMinute := int(onWall(from.In(loc)).Sub(date) / time.Minute)

	var (
		best       time.Time
		bestMinute int
	)

	for i := range s.times {
		minute := s.times[i]
		if direction < 0 {
			minute = s.times[len(s.times)-1-i]
		}

		if (fromMinute-minute)*direction > clockShift {
			continue
		}

		if !best.IsZero() && (minute-bestMinute)*direction > clockShift {
			break
		}

		for _, instant := range s.instants(date, minute, loc) {
			if instant.Compare(from) == direction && (best.IsZero() || instant.Compare(best) == -direction) {
				best, bestMinute = instant, minute
			}
		}
	}

	return best
}

// Next is the first occurrence strictly after an instant. Zero when there is
// none within 9 years.
func (s *Schedule) Next(after time.Time, loc *time.Location) time.Time {
	return s.search(after, loc, 1)
}

// Prev is the last occurrence strictly before an instant. Zero when there is
// none within 9 years.
func (s *Schedule) Prev(before time.Time, loc *time.Location) time.Time {
	return s.search(before, loc, -1)
}

// dayGaps measures the longest and the shortest number of days between two
// days that have occurrences. Zero when no day has.
func (s *Schedule) dayGaps() (int, int) {
	longest, shortest, last := 0, 0, -1

	for day := range gapDays {
		if !s.matchesDay(gapStart.AddDate(0, 0, day)) {
			continue
		}

		if last >= 0 {
			gap := day - last
			longest = max(longest, gap)

			if shortest == 0 || gap < shortest {
				shortest = gap
			}
		}

		last = day
	}

	return longest, shortest
}

// Gaps returns the shortest and the longest time between two occurrences. They
// are measured on the wall clock: a change of the clocks does not count.
func (s *Schedule) Gaps() (time.Duration, time.Duration) {
	longestDays, shortestDays := s.dayGaps()
	overnight := s.times[0] - s.times[len(s.times)-1]
	longest := longestDays*minsPerDay + overnight
	shortest := shortestDays*minsPerDay + overnight

	for i := 1; i < len(s.times); i++ {
		gap := s.times[i] - s.times[i-1]
		longest = max(longest, gap)
		shortest = min(shortest, gap)
	}

	return time.Duration(shortest) * time.Minute, time.Duration(longest) * time.Minute
}
