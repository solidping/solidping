package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlbase"
)

// TLS asset storage (spec 2026-07-26-01) — the database side of the
// certmagic.Storage implementation in internal/tlsedge.
//
// Prefix queries use LIKE 'prefix%' ESCAPE '\', NOT a half-open key range
// (key >= prefix AND key < prefix⁺). Postgres' < / >= on text honor the
// database COLLATION, and every common non-C collation (en_US.utf8 — the
// default of the official postgres image and of most distro installs) treats
// '/' as primary-ignorable: the range's upper bound 'certificates0' then sorts
// BELOW real keys such as 'certificates/ca/example.com', so the range matches
// ZERO rows and List/Delete silently do nothing. LIKE compares
// character-by-character regardless of collation, and it is what the
// text_pattern_ops index in migration 008_v0_7_0 was created to serve.
//
// The SQLite twin (internal/db/sqlite/tls_storage.go) deliberately keeps the
// key range: SQLite compares TEXT with the byte-exact BINARY collation, and its
// LIKE is ASCII-case-insensitive by default — which would wrongly conflate keys
// differing only in case (certmagic embeds ACME account e-mails in keys).
//
// SECURITY: these rows hold ACME account keys and certificate PRIVATE KEYS.
// Only internal/tlsedge may call these methods; never expose them via an API,
// export, or debug surface.

// tlsStoragePrefixLike returns the LIKE pattern matching every key that starts
// with prefix. LIKE metacharacters the prefix itself may contain (% _ \ — a
// CA-derived issuer path could grow one) are escaped with a backslash, so the
// pattern must always be used with ESCAPE '\'.
func tlsStoragePrefixLike(prefix string) string {
	escaper := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

	return escaper.Replace(prefix) + "%"
}

// tlsStorageKeyLikeExpr is the WHERE fragment every prefix query uses; its
// single placeholder takes a tlsStoragePrefixLike pattern. Postgres runs with
// standard_conforming_strings on, so '\' here is one literal backslash.
const tlsStorageKeyLikeExpr = `key LIKE ? ESCAPE '\'`

// TLSStorageDelete removes the key and, since certmagic keys are path-like,
// every key nested under it ("<key>/..."). Deleting a missing key is not an
// error — certmagic only requires that the key be gone afterwards.
func (s *Service) TLSStorageDelete(ctx context.Context, key string) error {
	query := s.db.NewDelete().
		Model((*models.TLSStorageEntry)(nil)).
		Where("key = ?", key).
		WhereOr(tlsStorageKeyLikeExpr, tlsStoragePrefixLike(key+"/"))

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
		query = query.
			Where("key = ?", prefix).
			WhereOr(tlsStorageKeyLikeExpr, tlsStoragePrefixLike(prefix+"/"))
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
