package i18n_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/i18n"
)

func TestWeekdayTime(t *testing.T) {
	t.Parallel()

	now := func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }
	at := time.Date(2027, 2, 1, 2, 15, 0, 0, time.UTC)

	for lang, want := range map[string]string{
		"en": "Monday 1 February at 03:15",
		"fr": "lundi 1er février à 03:15",
		"de": "Montag, 1. Februar um 03:15",
		"pl": "poniedziałek, 1 lut, 03:15",
	} {
		loc := i18n.New(lang, "Europe/Paris").WithClock(now)
		require.Equal(t, want, loc.WeekdayTime(at), lang)
		require.Contains(t, loc.WeekdayTime(at.AddDate(1, 0, 0)), "2028", lang)
	}

	require.Equal(t, "already worded", i18n.New("en", "").WeekdayTime("already worded"))
}
