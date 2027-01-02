package cronexpr_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/cronexpr"
)

const layout = "2006-01-02 15:04"

// runs lists the next occurrences, in local time with the offset when asked.
func runs(t *testing.T, expression, zone, from string, count int, format string) []string {
	t.Helper()
	r := require.New(t)

	schedule, err := cronexpr.Parse(expression)
	r.NoError(err)

	loc, err := time.LoadLocation(zone)
	r.NoError(err)

	at, err := time.ParseInLocation("2006-01-02 15:04:05", from, loc)
	r.NoError(err)

	found := make([]string, 0, count)

	for range count {
		next := schedule.Next(at, loc)
		r.False(next.IsZero())
		r.True(next.After(at))
		// Prev is the inverse of Next, whatever the clocks do.
		r.True(schedule.Prev(next.Add(time.Nanosecond), loc).Equal(next))

		if prev := schedule.Prev(next, loc); len(found) > 0 {
			r.True(prev.Equal(at), "Prev(%s) = %s, want %s", next, prev, at)
		}

		found = append(found, next.Format(format))
		at = next
	}

	return found
}

// The vectors of the website (src/lib/tools/cron.test.ts) start on Thursday 1
// January 2026 at 10:30:15.
func TestNext(t *testing.T) {
	t.Parallel()

	const from = "2026-01-01 10:30:15"

	for _, tc := range []struct {
		expression string
		want       []string
	}{
		{"@daily", []string{"2026-01-02 00:00"}},
		{"@midnight", []string{"2026-01-02 00:00"}},
		{"@hourly", []string{"2026-01-01 11:00"}},
		{"@WEEKLY", []string{"2026-01-04 00:00"}},
		{"@monthly", []string{"2026-02-01 00:00"}},
		{"@yearly", []string{"2027-01-01 00:00"}},
		{"@annually", []string{"2027-01-01 00:00"}},
		{"* * * * *", []string{"2026-01-01 10:31", "2026-01-01 10:32", "2026-01-01 10:33"}},
		{"0 9 * * 1-5", []string{
			"2026-01-02 09:00", "2026-01-05 09:00", "2026-01-06 09:00", "2026-01-07 09:00", "2026-01-08 09:00",
		}},
		{"0 9 * * MON-fri", []string{"2026-01-02 09:00", "2026-01-05 09:00"}},
		// The 15th, or any Monday.
		{"0 0 15 * 1", []string{"2026-01-05 00:00", "2026-01-12 00:00", "2026-01-15 00:00"}},
		// A step over the whole field is a restriction, "*/1" is not.
		{"0 0 */10 * 1", []string{"2026-01-05 00:00", "2026-01-11 00:00"}},
		{"0 0 */1 * 1", []string{"2026-01-05 00:00", "2026-01-12 00:00"}},
		{"0 0 29 2 *", []string{"2028-02-29 00:00", "2032-02-29 00:00"}},
		{"*/15 9-10 * * *", []string{"2026-01-01 10:45", "2026-01-02 09:00", "2026-01-02 09:15"}},
		{"0,15,30,45 8-18 * * 1-5", []string{
			"2026-01-01 10:45", "2026-01-01 11:00", "2026-01-01 11:15", "2026-01-01 11:30", "2026-01-01 11:45",
		}},
		{"5/25 12 * * *", []string{"2026-01-01 12:05", "2026-01-01 12:30", "2026-01-01 12:55"}},
		{"10-30/10 12 * * *", []string{"2026-01-01 12:10", "2026-01-01 12:20", "2026-01-01 12:30"}},
		{"0 12 * JAN,jul SUN", []string{"2026-01-04 12:00", "2026-01-11 12:00"}},
		{"0 0 * * 7", []string{"2026-01-04 00:00", "2026-01-11 00:00"}},
		{"0 0 * * 0", []string{"2026-01-04 00:00", "2026-01-11 00:00"}},
		{"0 0 * * 5-7", []string{"2026-01-02 00:00", "2026-01-03 00:00", "2026-01-04 00:00", "2026-01-09 00:00"}},
		{"0 0 31 * *", []string{"2026-01-31 00:00", "2026-03-31 00:00"}},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, runs(t, tc.expression, "UTC", from, len(tc.want), layout))
		})
	}
}

func TestNextWhenTheClocksChange(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, expression, zone, from string
		want                         []string
	}{
		// 28 March 2027: 02:00 becomes 03:00 in Paris.
		{"fixed time in the skipped hour", "30 2 * * *", "Europe/Paris", "2027-03-27 00:00:00", []string{
			"2027-03-27 02:30 +0100", "2027-03-29 02:30 +0200",
		}},
		{"fixed time after the skipped hour", "15 3 * * *", "Europe/Paris", "2027-03-27 12:00:00", []string{
			"2027-03-28 03:15 +0200", "2027-03-29 03:15 +0200",
		}},
		{"every hour, one is skipped", "0 * * * *", "Europe/Paris", "2027-03-28 00:30:00", []string{
			"2027-03-28 01:00 +0100", "2027-03-28 03:00 +0200", "2027-03-28 04:00 +0200",
		}},
		// 31 October 2027: 03:00 becomes 02:00 in Paris.
		{"fixed time in the repeated hour", "30 2 * * *", "Europe/Paris", "2027-10-30 12:00:00", []string{
			"2027-10-31 02:30 +0200", "2027-11-01 02:30 +0100",
		}},
		{"every half hour, two are repeated", "*/30 * * * *", "Europe/Paris", "2027-10-31 01:45:00", []string{
			"2027-10-31 02:00 +0200", "2027-10-31 02:30 +0200",
			"2027-10-31 02:00 +0100", "2027-10-31 02:30 +0100", "2027-10-31 03:00 +0100",
		}},
		{"a fixed hour with every quarter", "*/30 2 * * *", "Europe/Paris", "2027-10-31 00:00:00", []string{
			"2027-10-31 02:00 +0200", "2027-10-31 02:30 +0200", "2027-11-01 02:00 +0100",
		}},
		{"no daylight saving", "30 2 * * *", "Asia/Tokyo", "2027-03-27 12:00:00", []string{
			"2027-03-28 02:30 +0900", "2027-03-29 02:30 +0900",
		}},
		// The clocks go back at midnight: 23:00 to 23:59 is repeated.
		{"repeated over midnight", "30 * * * *", "America/Asuncion", "2023-03-25 22:45:00", []string{
			"2023-03-25 23:30 -0300", "2023-03-25 23:30 -0400", "2023-03-26 00:30 -0400",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want,
				runs(t, tc.expression, tc.zone, tc.from, len(tc.want), layout+" -0700"))
		})
	}
}

// 2100 is not a leap year: the longest search a date can need.
func TestNextLeapDayOverACentury(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	schedule, err := cronexpr.Parse("0 0 29 2 *")
	r.NoError(err)
	r.Equal("2104-02-29", schedule.Next(time.Date(2096, 3, 1, 0, 0, 0, 0, time.UTC), time.UTC).Format(time.DateOnly))
}

func TestParseErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ expression, message string }{
		{"", "empty"},
		{"  ", "empty"},
		{"* * * *", "expected 5 fields (minute hour day month weekday), found 4"},
		{"0 * * * * *", "seconds field is not supported"},
		{"* * * * * * *", "found 7"},
		{"60 * * * *", "minute field: 60 is out of range (0-59)"},
		{"* 24 * * *", "hour field: 24 is out of range (0-23)"},
		{"* * 0 * *", "day of month field: 0 is out of range (1-31)"},
		{"* * * 13 *", "month field: 13 is out of range (1-12)"},
		{"* * * * 8", "day of week field: 8 is out of range (0-7)"},
		{"*/0 * * * *", `minute field: "0" is not a valid step`},
		{"* */x * * *", `hour field: "x" is not a valid step`},
		{"1/2/3 * * * *", `minute field: "2/3" is not a valid step`},
		{"5-1 * * * *", `minute field: the range "5-1" goes backwards`},
		{"* * 1-x * *", `day of month field: "x" is not a valid day of month`},
		{"-1 * * * *", "minute field"},
		{"a * * * *", `minute field: "a" is not a valid minute`},
		{"1,,2 * * * *", "minute field: empty item"},
		{"0 0 L * *", `day of month field: "L" uses L, W, #`},
		{"0 0 15W * *", "day of month field"},
		{"0 0 * * 1#2", "day of week field"},
		{"0 0 * * 5L", "day of week field"},
		{"@reboot", "@reboot has no time"},
		{"@sometimes", `unknown alias "@sometimes"`},
		{"@daily *", "found 2"},
		{"0 0 30 2 *", "no date matches the day of month and month fields"},
		{"0 0 31 4,6 *", "no date matches"},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			_, err := cronexpr.Parse(tc.expression)
			r.ErrorIs(err, cronexpr.ErrInvalid)
			r.ErrorContains(err, tc.message)
		})
	}
}

func TestGaps(t *testing.T) {
	t.Parallel()

	const day = 24 * time.Hour

	for _, tc := range []struct {
		expression        string
		shortest, longest time.Duration
	}{
		{"* * * * *", time.Minute, time.Minute},
		{"*/7 * * * *", 4 * time.Minute, 7 * time.Minute},
		{"@hourly", time.Hour, time.Hour},
		{"@daily", day, day},
		{"15 3 * * 1-5", day, 3 * day},
		{"0 9,17 * * 1-5", 8 * time.Hour, 64 * time.Hour},
		{"@weekly", 7 * day, 7 * day},
		{"@monthly", 28 * day, 31 * day},
		{"0 0 31 * *", 31 * day, 61 * day},
		{"@yearly", 365 * day, 366 * day},
		{"0 0 29 2 *", 1461 * day, 1461 * day},
		{"0 0 15 * 1", day, 7 * day},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			schedule, err := cronexpr.Parse(tc.expression)
			r.NoError(err)

			shortest, longest := schedule.Gaps()
			r.Equal(tc.shortest, shortest)
			r.Equal(tc.longest, longest)
		})
	}
}
