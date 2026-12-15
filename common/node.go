package common

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/bitomia/realm/common/cloudinit"
)

type NodeConfig struct {
	Name         string               `json:"name"`
	Description  string               `json:"description,omitempty"`
	Tags         []string             `json:"tags,omitempty"`
	Url          string               `json:"url"`
	Timeout      TimeoutConfig        `json:"timeout,omitempty"`
	CloudInit    *cloudinit.CloudInit `json:"cloud_init,omitempty"`
	Driver       NodeDriverID         `json:"driver,omitempty"`
	DriverConfig *any                 `json:"driver_config,omitempty"`
	Registries   []RegistryConfig     `json:"registries,omitempty"`
	Loads        []LoadConfig         `json:"loads,omitempty"`
}

type Node struct {
	Name        string
	Description string
	Tags        []string
	Url         string
	Timeout     TimeoutConfig
	CloudInit   *cloudinit.CloudInit
	Registries  []RegistryConfig
	Driver      NodeDriver
	Loads       []LoadConfig
}

func newNodeFromConfig(ctx NodeContext, config *NodeConfig) (*Node, error) {
	if config == nil {
		return nil, fmt.Errorf("nil config")
	}

	driver, err := BuildNodeDriver(ctx, NodeDriverConfig{Driver: config.Driver, DriverConfig: config.DriverConfig})
	if err != nil {
		return nil, err
	}

	agentURL, err := ResolveAgentURL(config)
	if err != nil {
		return nil, err
	}

	var node Node
	node.Name = config.Name
	node.Description = config.Description
	node.Tags = config.Tags
	node.Url = agentURL
	node.Timeout = config.Timeout.WithDefaults()
	node.CloudInit = config.CloudInit
	node.Registries = config.Registries
	node.Driver = driver
	node.Loads = config.Loads

	return &node, nil
}

func (n *Node) MarshalJSON() ([]byte, error) {
	return json.Marshal(NodeConfig{
		Name:         n.Name,
		Description:  n.Description,
		Tags:         n.Tags,
		Url:          n.Url,
		Timeout:      n.Timeout,
		CloudInit:    n.CloudInit,
		Registries:   n.Registries,
		Driver:       n.Driver.ID(),
		DriverConfig: n.Driver.Config().DriverConfig,
		Loads:        n.Loads,
	})
}

func (n *Node) UnmarshalJSON(data []byte) error {
	nodeConfig := NodeConfig{}
	if err := json.Unmarshal(data, &nodeConfig); err != nil {
		return err
	}

	// Check loads belong to this node
	for _, load := range nodeConfig.Loads {
		if load.Node != nodeConfig.Name {
			return fmt.Errorf("load '%s' belongs to node '%s', not to '%s'", load.Name, load.Node, nodeConfig.Name)
		}
	}

	if naux, err := newNodeFromConfig(NewNodeContext(nodeConfig.Name), &nodeConfig); err != nil {
		return err
	} else {
		n.Name = naux.Name
		n.Description = naux.Description
		n.Tags = naux.Tags
		n.Url = naux.Url
		n.Timeout = naux.Timeout
		n.CloudInit = naux.CloudInit
		n.Registries = naux.Registries
		n.Driver = naux.Driver
		n.Loads = naux.Loads

		return nil
	}
}

// SameNodeStaticConfig tells whether both nodes hold the same config,
// leaving out what can be updated on a running node (see SameLiveConfig and SameLoadsConfig)
func (n *Node) SameNodeStaticConfig(other *Node) bool {
	return n.Name == other.Name &&
		n.Url == other.Url &&
		reflect.DeepEqual(n.CloudInit, other.CloudInit) &&
		n.Driver.Config().Equal(other.Driver.Config())
}

// SameNodeLiveConfig tells whether both nodes hold the same description, tags, timeout and registries
func (n *Node) SameNodeLiveConfig(other *Node) bool {
	return n.Description == other.Description &&
		slices.Equal(n.Tags, other.Tags) &&
		n.Timeout == other.Timeout &&
		reflect.DeepEqual(n.Registries, other.Registries)
}

// SameLoadsConfig tells whether both nodes hold the same loads
func (n *Node) SameLoadsConfig(other *Node) bool {
	return sameLoads(n.Loads, other.Loads)
}

func sameLoads(loads []LoadConfig, other []LoadConfig) bool {
	if len(loads) != len(other) {
		return false
	}
	hashes := make(map[string]Hash, len(other))
	for _, load := range other {
		hashes[load.Name] = load.Hash()
	}
	for _, load := range loads {
		if hash, exists := hashes[load.Name]; !exists || hash != load.Hash() {
			return false
		}
	}
	return true
}
