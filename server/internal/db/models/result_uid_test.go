package models_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

func TestNewResultUIDIsAUUIDv7OfNow(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	before := time.Now().Add(-time.Second)
	first := uuid.MustParse(models.NewResultUID())
	second := uuid.MustParse(models.NewResultUID())

	for _, uid := range []uuid.UUID{first, second} {
		r.Equal(uuid.Version(7), uid.Version())
		r.Equal(uuid.RFC4122, uid.Variant())

		sec, nsec := uid.Time().UnixTime()
		r.WithinRange(time.Unix(sec, nsec), before, time.Now().Add(time.Second))
	}

	r.Less(first.String(), second.String(), "the UIDs of a process sort by creation")
	r.Equal(first[8:], second[8:], "the random part is drawn once per process")
}

// The random part is shared, so uniqueness rests on the timestamp part alone:
// it must hold for UIDs created faster than the clock ticks.
func TestNewResultUIDIsUniqueUnderConcurrency(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	const (
		goroutines = 16
		perRoutine = 5000
	)

	uids := make([][]string, goroutines)

	var group sync.WaitGroup

	for i := range goroutines {
		group.Go(func() {
			for range perRoutine {
				uids[i] = append(uids[i], models.NewResultUID())
			}
		})
	}

	group.Wait()

	seen := make(map[string]struct{}, goroutines*perRoutine)

	for _, batch := range uids {
		for _, uid := range batch {
			seen[uid] = struct{}{}
		}
	}

	r.Len(seen, goroutines*perRoutine)
}
