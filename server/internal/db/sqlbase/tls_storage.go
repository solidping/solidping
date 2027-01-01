package sqlbase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TLSStorageStore upserts an asset, refreshing its modification time.
func (s *Store) TLSStorageStore(ctx context.Context, key string, value []byte) error {
	entry := &models.TLSStorageEntry{Key: key, Value: value, ModifiedAt: time.Now()}

	_, err := s.db.NewInsert().
		Model(entry).
		On("CONFLICT (key) DO UPDATE").
		Set("value = EXCLUDED.value").
		Set("modified_at = EXCLUDED.modified_at").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("tls storage store %q: %w", key, err)
	}

	return nil
}

// TLSStorageLoad returns the stored bytes for key, or sql.ErrNoRows (wrapped)
// when the key does not exist.
func (s *Store) TLSStorageLoad(ctx context.Context, key string) ([]byte, error) {
	var entry models.TLSStorageEntry

	err := s.db.NewSelect().
		Model(&entry).
		Where("key = ?", key).
		Limit(1).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("tls storage load %q: %w", key, err)
	}

	return entry.Value, nil
}

// TLSStorageExists reports whether the key exists as a stored value.
func (s *Store) TLSStorageExists(ctx context.Context, key string) (bool, error) {
	exists, err := s.db.NewSelect().
		Model((*models.TLSStorageEntry)(nil)).
		Where("key = ?", key).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("tls storage exists %q: %w", key, err)
	}

	return exists, nil
}

// TLSStorageKeyRow is the value-free projection List/Stat scan into, so a
// listing never pulls certificate private keys into memory.
type TLSStorageKeyRow struct {
	Key        string    `bun:"key"`
	ModifiedAt time.Time `bun:"modified_at"`
	ValueLen   int64     `bun:"value_len"`
}

// TLSStorageStat returns metadata for one key, or sql.ErrNoRows (wrapped) when
// it does not exist.
func (s *Store) TLSStorageStat(ctx context.Context, key string) (models.TLSStorageKeyInfo, error) {
	var row TLSStorageKeyRow

	err := s.db.NewSelect().
		TableExpr("tls_storage").
		Column("key", "modified_at").
		ColumnExpr("length(value) AS value_len").
		Where("key = ?", key).
		Limit(1).
		Scan(ctx, &row)
	if err != nil {
		return models.TLSStorageKeyInfo{}, fmt.Errorf("tls storage stat %q: %w", key, err)
	}

	return models.TLSStorageKeyInfo{Key: row.Key, Size: row.ValueLen, ModifiedAt: row.ModifiedAt}, nil
}

// TLSStorageAcquireLock atomically claims the named lock for owner until
// expiresAt. It succeeds when the lock is free OR the current holder's lease
// has expired (a crashed issuance must not wedge renewals forever); it returns
// false — not an error — when a live holder still owns it.
func (s *Store) TLSStorageAcquireLock(
	ctx context.Context, key, owner string, expiresAt time.Time,
) (bool, error) {
	// Raw SQL so the DO UPDATE ... WHERE can name the existing row
	// unambiguously (bun's builder aliases the INSERT target).
	const query = `INSERT INTO tls_storage_locks (key, owner, expires_at)
VALUES (?, ?, ?)
ON CONFLICT (key)
DO UPDATE SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at
WHERE tls_storage_locks.expires_at < ?`

	res, err := s.db.NewRaw(query, key, owner, expiresAt, time.Now()).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("tls storage acquire lock %q: %w", key, err)
	}

	n, _ := res.RowsAffected()

	return n > 0, nil
}

// TLSStorageRefreshLock extends the lease of a lock this owner still holds.
// Returns false when the lock was lost (taken over or released), so the caller
// can stop refreshing.
func (s *Store) TLSStorageRefreshLock(
	ctx context.Context, key, owner string, expiresAt time.Time,
) (bool, error) {
	res, err := s.db.NewUpdate().
		Model((*models.TLSStorageLock)(nil)).
		Set("expires_at = ?", expiresAt).
		Where("key = ?", key).
		Where("owner = ?", owner).
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("tls storage refresh lock %q: %w", key, err)
	}

	n, _ := res.RowsAffected()

	return n > 0, nil
}

// TLSStorageReleaseLock drops a lock this owner holds. Releasing a lock that is
// already gone (or was taken over) is a no-op, never an error.
func (s *Store) TLSStorageReleaseLock(ctx context.Context, key, owner string) error {
	_, err := s.db.NewDelete().
		Model((*models.TLSStorageLock)(nil)).
		Where("key = ?", key).
		Where("owner = ?", owner).
		Exec(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("tls storage release lock %q: %w", key, err)
	}

	return nil
}
