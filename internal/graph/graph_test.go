package graph

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddVertexAndEdge(t *testing.T) {
	g := New()
	require.NoError(t, g.AddVertex("web"))
	require.NoError(t, g.AddVertex("db"))
	assert.ErrorIs(t, g.AddVertex("web"), ErrVertexAlreadyExists)

	require.NoError(t, g.AddEdge("web", "db"))
	assert.ErrorIs(t, g.AddEdge("web", "db"), ErrEdgeAlreadyExists)
	assert.ErrorIs(t, g.AddEdge("web", "cache"), ErrVertexNotFound)
	assert.ErrorIs(t, g.AddEdge("cache", "web"), ErrVertexNotFound)

	assert.Equal(t, map[string]map[string]struct{}{
		"web": {"db": {}},
		"db":  {},
	}, g.AdjacencyMap())
}

func TestAddEdgePreventsCycles(t *testing.T) {
	g := New()
	for _, v := range []string{"a", "b", "c"} {
		require.NoError(t, g.AddVertex(v))
	}
	require.NoError(t, g.AddEdge("a", "b"))
	require.NoError(t, g.AddEdge("b", "c"))

	assert.ErrorIs(t, g.AddEdge("c", "a"), ErrEdgeCreatesCycle)
	assert.ErrorIs(t, g.AddEdge("a", "a"), ErrEdgeCreatesCycle)
	assert.NoError(t, g.AddEdge("a", "c"))
}
