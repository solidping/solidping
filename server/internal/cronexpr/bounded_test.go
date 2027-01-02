package cronexpr

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// repeat lists an item count times.
func repeat(item string, count int) string {
	return strings.Repeat(item+",", count-1) + item
}

// A repeated item must cost nothing: the list of minutes times hours was once
// built with its duplicates, and a short expression took gigabytes
// (GHSA-2pjg-66vf-mg57). The repetitions stay few here, so that this test fails
// without using that memory.
func TestRepeatedItemsCostNothing(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, single, repeated string
		times                  int
	}{
		{"one time", "15 3 * * *", repeat("15", 40) + " " + repeat("3", 60) + " * * *", 1},
		{"every minute", "* * * * *", repeat("*", 4) + " " + repeat("*", 4) + " * * *", minsPerDay},
		{
			"every field", "*/20 8-9 1 JAN 7",
			repeat("*/20", 3) + " " + repeat("8-9", 3) + " " + repeat("1", 3) + " " + repeat("JAN", 3) + " 0,7,SUN", 6,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			single, err := Parse(tc.single)
			r.NoError(err)

			r.LessOrEqual(len(tc.repeated), MaxLength)
			repeated, err := Parse(tc.repeated)
			r.NoError(err)

			r.Equal(single, repeated)
			r.Len(repeated.times, tc.times)
			r.LessOrEqual(cap(repeated.times), minsPerDay, "the duplicates were built")
		})
	}
}

func TestFieldHoldsEachValueOnce(t *testing.T) {
	t.Parallel()

	specs := fieldSpecs()

	for _, tc := range []struct {
		field int
		text  string
		want  []int
	}{
		{0, "5,5,5", []int{5}},
		{0, "59,*/30,0,30-59/29", []int{0, 30, 59}},
		{1, "8-10,9-11,23", []int{8, 9, 10, 11, 23}},
		{4, "0,7,SUN", []int{0, 7}},
	} {
		t.Run(tc.text, func(t *testing.T) {
			t.Parallel()

			values, err := specs[tc.field].parse(tc.text)
			require.NoError(t, err)
			require.Equal(t, len(tc.want), values.count())

			for _, value := range tc.want {
				require.True(t, values[value], value)
			}
		})
	}
}

func TestParseMaxLength(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	// The last item is "00", a valid way to write 0, to reach the exact length.
	longest := repeat("0", 124) + "0 0 * * *"
	r.Len(longest, MaxLength)

	_, err := Parse(longest)
	r.NoError(err)

	_, err = Parse("0" + longest)
	r.ErrorIs(err, ErrInvalid)
	r.EqualError(err, "invalid cron expression: the expression has 257 bytes, the limit is 256")
}
