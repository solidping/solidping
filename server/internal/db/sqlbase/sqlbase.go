// Package sqlbase is the part of the database layer that PostgreSQL and SQLite
// share: every query that bun renders for both, and every one whose SQL means
// the same on both.
//
// Both backends embed Store, and keep only what depends on the engine: JSON and
// date functions, casts, row locks, migrations, opening the database. A query
// goes here unless it needs one of those. Store cannot call a method of the
// backend that embeds it: a method that needs one belongs to the backend.
package sqlbase

import "github.com/uptrace/bun"

// Store implements the shared methods of db.Service on a database.
type Store struct {
	db *bun.DB
}

// New creates a Store on an open database.
func New(bunDB *bun.DB) *Store {
	return &Store{db: bunDB}
}
