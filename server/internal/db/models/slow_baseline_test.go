package models_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

func TestSlowBaselineScanAndValue(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	value, err := models.SlowBaseline(nil).Value()
	r.NoError(err)
	r.Nil(value, "never computed is NULL")

	value, err = models.SlowBaseline{}.Value()
	r.NoError(err)
	r.Equal("{}", value, "still learning is an empty object")

	baseline := models.SlowBaseline{"stale": {}}

	for _, raw := range []any{`{"eu":{"usualMs":320,"samples":60}}`, []byte(`{"eu":{"usualMs":320,"samples":60}}`)} {
		r.NoError(baseline.Scan(raw))
		r.Equal(models.SlowBaseline{"eu": {UsualMs: 320, Samples: 60}}, baseline)
	}

	r.NoError(baseline.Scan(nil))
	r.Nil(baseline)
	r.Error(baseline.Scan("not json"))
}

func TestComparesWithUsual(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	check := models.NewCheck("org", "acme", "http")
	r.True(check.ComparesWithUsual(), "a new check does")

	threshold := 900
	check.SlowThresholdMs = &threshold
	r.False(check.ComparesWithUsual(), "a number somebody typed wins")
	r.False((&models.Check{}).ComparesWithUsual(), "a path that sets nothing stays off")
}
