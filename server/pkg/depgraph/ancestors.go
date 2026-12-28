package depgraph

// Ancestors returns the UID of every check that `uid` depends on, directly or
// through other checks. There is no depth limit: the visited set ends the walk,
// even on a graph that already holds a cycle. `uid` itself is in the result
// only when it is part of such a cycle.
func Ancestors(edges []Edge, uid string) map[string]struct{} {
	parents := make(map[string][]string, len(edges))
	for idx := range edges {
		edge := &edges[idx]
		parents[edge.ChildUID] = append(parents[edge.ChildUID], edge.ParentUID)
	}

	ancestors := make(map[string]struct{})
	stack := []string{uid}

	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		for _, parent := range parents[current] {
			if _, seen := ancestors[parent]; seen {
				continue
			}

			ancestors[parent] = struct{}{}
			stack = append(stack, parent)
		}
	}

	return ancestors
}

// ClosesCycle reports whether adding parent -> child to the graph closes a
// cycle: the child is the parent itself, or one of its ancestors.
func ClosesCycle(edges []Edge, parentUID, childUID string) bool {
	if parentUID == childUID {
		return true
	}

	_, found := Ancestors(edges, parentUID)[childUID]

	return found
}
