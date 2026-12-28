package checks_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/handlers/checks"
)

// TestCycleBehindManyDescendantsIsRefused pins that the import, the PUT by slug
// and the validation of a check see a cycle however far it is: they used to
// stop after 32 checks and answer "no cycle" (spec 2026-12-28-04).
func TestCycleBehindManyDescendantsIsRefused(t *testing.T) {
	t.Parallel()

	const length = 40

	// chk-0 -> chk-1 -> ... -> chk-39
	chain := func(t *testing.T, org string) *depsFixture {
		t.Helper()

		f := newDepsFixture(t, org)
		require.NoError(t, f.upsert(t, "chk-0", nil))

		for idx := 1; idx < length; idx++ {
			require.NoError(t, f.upsert(t, fmt.Sprintf("chk-%d", idx), &[]checks.ExportedDependency{
				{ParentSlug: fmt.Sprintf("chk-%d", idx-1), Kind: "hard"},
			}))
		}

		return f
	}

	closing := []checks.ExportedDependency{{ParentSlug: fmt.Sprintf("chk-%d", length-1), Kind: "hard"}}

	t.Run("import", func(t *testing.T) {
		t.Parallel()

		r := require.New(t)
		f := chain(t, "cycle-import")

		res, err := f.svc.ImportChecks(t.Context(), f.org, &checks.ExportDocument{
			Version: 1,
			Checks: []checks.ExportCheck{{
				Name: "chk-0", Slug: "chk-0", Type: "http", Enabled: true,
				Config:    map[string]any{"url": "https://chk-0.acme.com"},
				DependsOn: closing,
			}},
		}, false)
		r.NoError(err)
		r.Len(res.Errors, 1)
		r.Contains(res.Errors[0].Error, "cycle detected")

		edges, err := f.db.ListCheckDependencyParents(t.Context(), f.uidOf(t, "chk-0"))
		r.NoError(err)
		r.Empty(edges)
	})

	t.Run("upsert", func(t *testing.T) {
		t.Parallel()

		r := require.New(t)
		f := chain(t, "cycle-upsert")

		r.ErrorContains(f.upsert(t, "chk-0", &closing), "cycle detected")

		edges, err := f.db.ListCheckDependencyParents(t.Context(), f.uidOf(t, "chk-0"))
		r.NoError(err)
		r.Empty(edges)
	})
}
