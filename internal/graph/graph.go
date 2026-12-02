package graph

import (
	"errors"
	"fmt"
)

var (
	ErrVertexAlreadyExists = errors.New("vertex already exists")
	ErrVertexNotFound      = errors.New("vertex not found")
	ErrEdgeAlreadyExists   = errors.New("edge already exists")
	ErrEdgeCreatesCycle    = errors.New("edge would create a cycle")
)

// Direct acyclic graph
type Graph struct {
	adjacency map[string]map[string]struct{}
}

func New() *Graph {
	return &Graph{adjacency: make(map[string]map[string]struct{})}
}

func (g *Graph) AddVertex(v string) error {
	if _, exists := g.adjacency[v]; exists {
		return ErrVertexAlreadyExists
	}
	g.adjacency[v] = make(map[string]struct{})

	return nil
}

func (g *Graph) AddEdge(from, to string) error {
	if _, exists := g.adjacency[from]; !exists {
		return fmt.Errorf("source %q: %w", from, ErrVertexNotFound)
	}
	if _, exists := g.adjacency[to]; !exists {
		return fmt.Errorf("target %q: %w", to, ErrVertexNotFound)
	}
	if _, exists := g.adjacency[from][to]; exists {
		return ErrEdgeAlreadyExists
	}
	if from == to || g.reachable(to, from) {
		return ErrEdgeCreatesCycle
	}
	g.adjacency[from][to] = struct{}{}

	return nil
}

func (g *Graph) AdjacencyMap() map[string]map[string]struct{} {
	return g.adjacency
}

func (g *Graph) reachable(from, to string) bool {
	visited := make(map[string]bool)
	stack := []string{from}
	for len(stack) > 0 {
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if v == to {
			return true
		}
		if visited[v] {
			continue
		}
		visited[v] = true
		for next := range g.adjacency[v] {
			stack = append(stack, next)
		}
	}
	return false
}
