package oncall

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

func TestValidateHoursRefusesARepeatedDay(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	r.NoError(ValidateHours(hoursOf(allDays(), "09:00", "18:00")))

	err := ValidateHours(hoursOf([]int{0, 1, 0}, "09:00", "18:00"))
	r.ErrorIs(err, ErrInvalidHours)
	r.ErrorIs(err, errRangeTwice)

	// Two ranges may share a day.
	r.NoError(ValidateHours(models.ActiveHours{
		{Days: []int{0}, From: "09:00", To: "12:00"},
		{Days: []int{0}, From: "14:00", To: "18:00"},
	}))
}
