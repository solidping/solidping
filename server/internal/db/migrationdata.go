package db

import (
	"context"

	"github.com/uptrace/bun"
)

// RunMigrationDataSteps runs the data halves of the migrations: what SQL alone
// cannot do. Both engines call it right after their migrator, on every boot and
// before anything else reads the tables. Every step is idempotent.
func RunMigrationDataSteps(ctx context.Context, bunDB *bun.DB) error {
	// 024's hash-user-tokens section (spec 2026-09-25-23).
	if _, err := HashPlaintextUserTokens(ctx, bunDB); err != nil {
		return err
	}

	// The hash-tokens-at-rest work (issue #1641): subscriber confirm/unsubscribe
	// tokens and iCal feed secrets.
	if _, err := HashPlaintextPresentedTokens(ctx, bunDB); err != nil {
		return err
	}

	// 071's scim-addresses section (spec 2026-12-31-04).
	return BackfillSCIMAddresses(ctx, bunDB)
}
