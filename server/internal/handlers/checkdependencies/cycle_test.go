package checkdependencies

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestCreate_RefusesACycleBehindManyDescendants pins that the cycle check has
// no limit: with more than 32 descendants it used to stop early and answer "no
// cycle" (spec 2026-12-28-04).
func TestCreate_RefusesACycleBehindManyDescendants(t *testing.T) {
	t.Parallel()

	const descendants = 40

	shapes := map[string]func(root string, uids []string) (parents []string, last string){
		// root -> c0 -> c1 -> ... : the last one is 40 levels down.
		"deep": func(root string, uids []string) ([]string, string) {
			return append([]string{root}, uids[:len(uids)-1]...), uids[len(uids)-1]
		},
		// root -> c0, root -> c1, ...
		"wide": func(root string, uids []string) ([]string, string) {
			parents := make([]string, len(uids))
			for idx := range parents {
				parents[idx] = root
			}

			return parents, uids[0]
		},
	}

	for name, shape := range shapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx := t.Context()
			dbSvc := graphFixtureDB(t)
			org, _, _, root := seedGraphOrg(t, dbSvc)

			uids := make([]string, descendants)
			for idx := range uids {
				check := models.NewCheck(org.UID, fmt.Sprintf("descendant-%d", idx), "http")
				r.NoError(dbSvc.CreateCheck(ctx, check))
				uids[idx] = check.UID
			}

			top := models.NewCheck(org.UID, "top", "http")
			r.NoError(dbSvc.CreateCheck(ctx, top))

			parents, last := shape(root.UID, uids)
			for idx, parentUID := range parents {
				r.NoError(dbSvc.CreateCheckDependency(ctx, models.NewCheckDependency(
					org.UID, parentUID, uids[idx], models.CheckDependencyKindHard, nil)))
			}

			r.NoError(dbSvc.CreateCheckDependency(ctx, models.NewCheckDependency(
				org.UID, last, top.UID, models.CheckDependencyKindHard, nil)))

			svc := NewService(dbSvc, DefaultCheckTimeoutFallback)

			// root -> ... -> last -> top, so top cannot become root's parent.
			_, err := svc.Create(ctx, org.Slug, root.UID, CreateDependencyRequest{ParentCheckUID: top.UID, Kind: "hard"})
			r.ErrorIs(err, ErrCycle)

			// The other way round only adds a shortcut.
			_, err = svc.Create(ctx, org.Slug, top.UID, CreateDependencyRequest{ParentCheckUID: root.UID, Kind: "hard"})
			r.NoError(err)
		})
	}
}
