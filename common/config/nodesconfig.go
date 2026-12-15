package config

import (
	"fmt"
	"slices"

	"github.com/bitomia/realm/common"
)

var (
	nodesConfig map[string]*common.Node = make(map[string]*common.Node)
)

func ResetNodesConfig() {
	nodesConfig = make(map[string]*common.Node)
}

func newNodeConfig(nodeName string, node *common.NodeConfig, driver common.NodeDriver) (*common.Node, error) {
	if _, exists := nodesConfig[nodeName]; exists {
		return nil, fmt.Errorf("node '%s' not unique", nodeName)
	}
	agentURL, err := common.ResolveAgentURL(node)
	if err != nil {
		return nil, err
	}

	nodesConfig[nodeName] = &common.Node{Name: nodeName, Description: node.Description, Tags: node.Tags, CloudInit: node.CloudInit, Registries: node.Registries, Url: agentURL, Timeout: node.Timeout.WithDefaults(), Driver: driver}
	return nodesConfig[nodeName], nil
}

func GetNodes(nodesFilter ...string) map[string]*common.Node {
	nodes := make(map[string]*common.Node)
	for _, node := range nodesConfig {
		if len(nodesFilter) == 0 || slices.Contains(nodesFilter, node.Name) {
			nodes[node.Name] = node
		}
	}
	return nodes
}
