package db

import (
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/pkg/depgraph"
)

// DependencyEdges turns dependency rows into the edges depgraph works on.
func DependencyEdges(deps []*models.CheckDependency) []depgraph.Edge {
	edges := make([]depgraph.Edge, 0, len(deps))
	for _, dep := range deps {
		edges = append(edges, depgraph.Edge{
			ParentUID: dep.ParentCheckUID,
			ChildUID:  dep.ChildCheckUID,
			Kind:      string(dep.Kind),
		})
	}

	return edges
}
