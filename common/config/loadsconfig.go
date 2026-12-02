package config

import (
	"fmt"
	"slices"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/internal/graph"
)

var (
	loadsConfig      map[string]*common.Load = make(map[string]*common.Load)
	loadsConfigGraph *graph.Graph
)

func ResetLoadsConfig() {
	loadsConfig = make(map[string]*common.Load)
	loadsConfigGraph = nil
}

func newLoadConfig(loadName string, node *common.Node, driver common.LoadDriver) (*common.Load, error) {
	if _, exists := loadsConfig[loadName]; exists {
		return nil, fmt.Errorf("load name not unique")
	}
	loadsConfig[loadName] = &common.Load{Name: loadName, Node: node, Driver: driver}
	return loadsConfig[loadName], nil
}

func newLoadsConfigGraph() error {
	loadsConfigGraph = graph.New()

	allLoads := GetLoadsFromConfig()
	for _, load := range allLoads {
		if err := loadsConfigGraph.AddVertex(load.Name); err != nil {
			return fmt.Errorf("failed to add node %s: %s", load.Name, err.Error())
		}
	}

	for _, load := range allLoads {
		for _, dep := range load.DependsOn {
			if err := loadsConfigGraph.AddEdge(load.Name, dep.Name); err != nil {
				return fmt.Errorf("failed to add edge %s -> %s: %s", load.Name, dep.Name, err.Error())
			}
		}
	}

	return nil
}

func GetLoadsFromConfig(loadsFilter ...string) map[string]*common.Load {
	loads := make(map[string]*common.Load)
	for _, load := range loadsConfig {
		if len(loadsFilter) == 0 || slices.Contains(loadsFilter, load.Name) {
			loads[load.Name] = load
		}
	}
	return loads
}

func GetLoadsConfigGraph() *graph.Graph {
	return loadsConfigGraph
}
