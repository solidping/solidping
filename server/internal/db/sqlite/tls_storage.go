package sqlite

import (
	"context"
	"fmt"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlbase"
)

// TLS asset storage (spec 2026-07-26-01) — the database side of the
// certmagic.Storage implementation in internal/tlsedge. Kept in step with the
// PostgreSQL twin (internal/db/postgres/tls_storage.go); the conditional upsert
// is portable across both engines.
//
// Prefix queries here use a half-open key RANGE (key >= prefix AND key <
// prefix⁺) rather than the LIKE 'prefix%' the PostgreSQL twin uses. This is a
// deliberate divergence, not drift: SQLite compares TEXT with the byte-exact
// BINARY collation, so the range is exactly right (and index-friendly), whereas
// SQLite's LIKE is ASCII-case-insensitive by default and would conflate keys
// differing only in case — certmagic embeds ACME account e-mails in keys. On
// Postgres the reverse holds: < / >= there honor the database collation, and
// every common non-C collation primary-ignores '/', which makes the range match
// zero rows (see the twin's header).
//
// SECURITY: these rows hold ACME account keys and certificate PRIVATE KEYS.
// Only internal/tlsedge may call these methods; never expose them via an API,
// export, or debug surface.

// tlsStoragePrefixEnd returns the exclusive upper bound of the key range that
// starts with prefix, or ok=false when no bound exists (an empty prefix, which
// means "every key").
func tlsStoragePrefixEnd(prefix string) (string, bool) {
	if prefix == "" {
		return "", false
	}

	buf := []byte(prefix)
	for i := len(buf) - 1; i >= 0; i-- {
		if buf[i] < 0xFF {
			buf[i]++

			return string(buf[:i+1]), true
		}
	}

	return "", false
}

// TLSStorageDelete removes the key and, since certmagic keys are path-like,
// every key nested under it ("<key>/..."). Deleting a missing key is not an
// error — certmagic only requires that the key be gone afterwards.
func (s *Service) TLSStorageDelete(ctx context.Context, key string) error {
	query := s.db.NewDelete().Model((*models.TLSStorageEntry)(nil)).Where("key = ?", key)

	if end, ok := tlsStoragePrefixEnd(key + "/"); ok {
		query = query.WhereOr("key >= ? AND key < ?", key+"/", end)
	}

	if _, err := query.Exec(ctx); err != nil {
		return fmt.Errorf("tls storage delete %q: %w", key, err)
	}

	return nil
}

// TLSStorageList returns metadata (never the value bytes) for the key itself
// and every key nested under it, sorted by key. An empty prefix lists
// everything.
func (s *Service) TLSStorageList(ctx context.Context, prefix string) ([]models.TLSStorageKeyInfo, error) {
	var rows []sqlbase.TLSStorageKeyRow

	// No Model(): this is a deliberate value-free projection, and binding the
	// anonymous row struct as a model would make bun invent a table name.
	query := s.db.NewSelect().
		TableExpr("tls_storage").
		Column("key", "modified_at").
		ColumnExpr("length(value) AS value_len").
		Order("key")

	if prefix != "" {
		if end, ok := tlsStoragePrefixEnd(prefix + "/"); ok {
			query = query.Where("key = ? OR (key >= ? AND key < ?)", prefix, prefix+"/", end)
		} else {
			query = query.Where("key = ?", prefix)
		}
	}

	if err := query.Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("tls storage list %q: %w", prefix, err)
	}

	out := make([]models.TLSStorageKeyInfo, len(rows))
	for i := range rows {
		out[i] = models.TLSStorageKeyInfo{
			Key: rows[i].Key, Size: rows[i].ValueLen, ModifiedAt: rows[i].ModifiedAt,
		}
	}

	return out, nil
}
