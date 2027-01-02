package cronexpr

import (
	"errors"
	"testing"
)

// FuzzParse covers the expressions a member writes: whatever the text, the
// times of a day are at most its minutes, each one once.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"15 3 * * 1-5", "0,15,30,45 8-18 * * 1-5", "*,*,* *,*,* * * *", "*/7 5/2 1,31 JAN-jun SUN,7", "@daily",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, expression string) {
		schedule, err := Parse(expression)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("the error does not wrap ErrInvalid: %v", err)
			}

			return
		}

		if len(expression) > MaxLength {
			t.Fatalf("accepted an expression of %d bytes", len(expression))
		}

		if len(schedule.times) == 0 || cap(schedule.times) > minsPerDay {
			t.Fatalf("%d times in a day, capacity %d", len(schedule.times), cap(schedule.times))
		}

		for i, minute := range schedule.times {
			if minute < 0 || minute >= minsPerDay || (i > 0 && minute <= schedule.times[i-1]) {
				t.Fatalf("times are not ascending minutes of a day: %v", schedule.times)
			}
		}
	})
}
