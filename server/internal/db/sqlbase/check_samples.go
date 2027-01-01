package sqlbase

import (
	"context"
	"time"

	"github.com/fclairamb/solidping/server/internal/db"
)

// PauseUnavailableSample implements db.Service (spec 2026-12-16-21).
func (s *Store) PauseUnavailableSample(ctx context.Context, checkUID string, now time.Time) (bool, error) {
	return db.PauseUnavailableSample(ctx, s.db, checkUID, now.UTC())
}

// MarkSampleOK implements db.Service (spec 2026-12-16-21).
func (s *Store) MarkSampleOK(ctx context.Context, checkUID string) (bool, error) {
	return db.MarkSampleOK(ctx, s.db, checkUID)
}

// ListNeverWorkedSampleUIDs implements db.Service (spec 2026-12-16-21).
func (s *Store) ListNeverWorkedSampleUIDs(ctx context.Context, orgUID string) ([]string, error) {
	return db.ListNeverWorkedSampleUIDs(ctx, s.db, orgUID)
}
