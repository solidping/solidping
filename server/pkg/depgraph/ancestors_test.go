package depgraph

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func edge(parent, child string) Edge {
	return Edge{ParentUID: parent, ChildUID: child, Kind: KindHard}
}

func TestAncestors(t *testing.T) {
	t.Parallel()

	chain := []Edge{edge("a", "b"), edge("b", "c")}

	long := make([]Edge, 0, 100)
	for idx := range 100 {
		long = append(long, edge(fmt.Sprintf("n%03d", idx), fmt.Sprintf("n%03d", idx+1)))
	}

	wide := make([]Edge, 0, 100)
	for idx := range 100 {
		wide = append(wide, edge(fmt.Sprintf("p%03d", idx), "x"))
	}

	parentsOf := func(edges []Edge) []string {
		uids := make([]string, 0, len(edges))
		for _, item := range edges {
			uids = append(uids, item.ParentUID)
		}

		return uids
	}

	tests := []struct {
		name  string
		edges []Edge
		uid   string
		want  []string
	}{
		{"no edge", nil, "a", nil},
		{"root of a chain", chain, "a", nil},
		{"end of a chain", chain, "c", []string{"a", "b"}},
		{
			"diamond",
			[]Edge{edge("top", "left"), edge("top", "right"), edge("left", "end"), edge("right", "end")},
			"end",
			[]string{"left", "right", "top"},
		},
		{"on a cycle", []Edge{edge("a", "b"), edge("b", "a")}, "a", []string{"a", "b"}},
		{"below a cycle", []Edge{edge("a", "b"), edge("b", "a"), edge("b", "c")}, "c", []string{"a", "b"}},
		{"unrelated part", append(slices.Clone(chain), edge("x", "y")), "y", []string{"x"}},
		{"100 levels", long, "n100", parentsOf(long)},
		{"100 parents", wide, "x", parentsOf(wide)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, slices.Sorted(maps.Keys(Ancestors(tt.edges, tt.uid))))
		})
	}
}

func TestClosesCycle(t *testing.T) {
	t.Parallel()

	edges := []Edge{edge("a", "b"), edge("b", "c")}

	require.True(t, ClosesCycle(nil, "a", "a"), "a check cannot depend on itself")
	require.True(t, ClosesCycle(edges, "c", "a"))
	require.True(t, ClosesCycle(edges, "c", "b"))
	require.False(t, ClosesCycle(edges, "a", "c"), "a shortcut is not a cycle")
	require.False(t, ClosesCycle(edges, "a", "new"))
}
