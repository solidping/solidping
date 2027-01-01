package clock_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/utils/clock"
)

func TestFakeAdvanceNow(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	clk := clock.NewFake(start)

	r.Equal(start, clk.Now())

	clk.Advance(10 * time.Second)
	r.Equal(start.Add(10*time.Second), clk.Now())

	clk.Advance(5 * time.Minute)
	r.Equal(start.Add(10*time.Second+5*time.Minute), clk.Now())
}

func TestRealImplementsClock(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	var clk clock.Clock = clock.Real{}
	before := time.Now()
	now := clk.Now()
	after := time.Now()

	r.False(now.Before(before))
	r.False(now.After(after))
}
