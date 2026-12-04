package api

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/common/cloudinit"
)

type fakeNodeDriver struct {
	powerOnMode  common.RunMode
	powerOnCalls int
}

func (d *fakeNodeDriver) ID() common.NodeDriverID { return "fake_node_driver" }

func (d *fakeNodeDriver) Info() (common.NodeDriverInfo, error) {
	return common.NewNodeDriverInfo(d.ID(), nil, common.WithPowerOnMode(d.powerOnMode))
}

func (d *fakeNodeDriver) Config() common.NodeDriverConfig {
	return common.NodeDriverConfig{Driver: d.ID()}
}

func (d *fakeNodeDriver) PowerOn(_ *cloudinit.CloudInit) error {
	d.powerOnCalls++
	return nil
}

func (d *fakeNodeDriver) PowerOff() error                          { return nil }
func (d *fakeNodeDriver) Shutdown(_ string, _ uint32) error        { return nil }
func (d *fakeNodeDriver) Restart(_ string, _ uint32) error         { return nil }
func (d *fakeNodeDriver) State() (common.NodeState, error)         { return common.NodeState{}, nil }
func (d *fakeNodeDriver) UpdateStatus() (common.NodeStatus, error) { return common.NodeStatus{}, nil }

func TestPowerOnNodeRejectsClientMode(t *testing.T) {
	driver := &fakeNodeDriver{powerOnMode: common.ClientMode}

	err := PowerOnNode(&common.Node{Name: "n1", Driver: driver})

	assert.ErrorContains(t, err, "poweron expects agent mode")
	assert.Equal(t, 0, driver.powerOnCalls)
}

func TestPowerOnNodeAgentMode(t *testing.T) {
	driver := &fakeNodeDriver{powerOnMode: common.AgentMode}

	err := PowerOnNode(&common.Node{Name: "n1", Driver: driver})

	assert.NoError(t, err)
	assert.Equal(t, 1, driver.powerOnCalls)
}

func TestSameLoadsConfigComparesLoads(t *testing.T) {
	newNode := func(loads map[string]any) *common.Node {
		node := &common.Node{Name: "n1", Driver: &fakeNodeDriver{}}
		for name, config := range loads {
			node.Loads = append(node.Loads, common.LoadConfig{Name: name, Node: node.Name, Driver: "fake_load_driver", DriverConfig: config})
		}
		return node
	}

	current := newNode(map[string]any{"web": "v1", "db": "v1"})

	assert.True(t, newNode(map[string]any{"db": "v1", "web": "v1"}).SameLoadsConfig(current))
	assert.False(t, newNode(map[string]any{"web": "v2", "db": "v1"}).SameLoadsConfig(current))
	assert.False(t, newNode(map[string]any{"web": "v1"}).SameLoadsConfig(current))
	assert.False(t, newNode(map[string]any{"web": "v1", "cache": "v1"}).SameLoadsConfig(current))
}

func TestSameLiveConfigComparesTimeoutAndRegistries(t *testing.T) {
	newNode := func(start common.Duration, registries ...string) *common.Node {
		node := &common.Node{Name: "n1", Url: "http://n1", Driver: &fakeNodeDriver{}, Timeout: common.TimeoutConfig{Start: start}}
		for _, host := range registries {
			node.Registries = append(node.Registries, common.RegistryConfig{Host: host})
		}
		return node
	}

	current := newNode(10, "ghcr.io")

	assert.True(t, newNode(10, "ghcr.io").SameNodeLiveConfig(current))
	assert.False(t, newNode(20, "ghcr.io").SameNodeLiveConfig(current))
	assert.False(t, newNode(10, "docker.io").SameNodeLiveConfig(current))
	assert.False(t, newNode(10).SameNodeLiveConfig(current))

	// Timeout and registries can be updated on a running node
	assert.True(t, newNode(20, "docker.io").SameNodeStaticConfig(current))

	moved := newNode(10, "ghcr.io")
	moved.Url = "http://n2"
	assert.False(t, moved.SameNodeStaticConfig(current))
}

func TestCheckStaleDeployments(t *testing.T) {
	newNode := func(loads map[string]any) *common.Node {
		node := &common.Node{Name: "n1", Driver: &fakeNodeDriver{}}
		for name, config := range loads {
			node.Loads = append(node.Loads, common.LoadConfig{Name: name, Node: node.Name, Driver: "fake_load_driver", DriverConfig: config})
		}
		return node
	}
	deployed := func(names ...string) []common.Deployment {
		var deployments []common.Deployment
		for _, name := range names {
			deployments = append(deployments, common.Deployment{LoadName: name})
		}
		return deployments
	}

	current := newNode(map[string]any{"db": "v1"})

	// Nothing deployed: any config can be loaded
	assert.NoError(t, checkStaleDeployments(nil, newNode(map[string]any{"db": "v1"}), nil))
	assert.NoError(t, checkStaleDeployments(current, newNode(map[string]any{"db": "v2"}), nil))

	// A load added next to an unchanged deployed one
	assert.NoError(t, checkStaleDeployments(current, newNode(map[string]any{"db": "v1", "web": "v1"}), deployed("db")))

	// A deployed load which changed or left the config
	assert.ErrorContains(t, checkStaleDeployments(current, newNode(map[string]any{"db": "v2", "web": "v1"}), deployed("db")), "still provisioned: db")
	assert.ErrorContains(t, checkStaleDeployments(current, newNode(map[string]any{"web": "v1"}), deployed("db", "db")), "still provisioned: db")

	// Deployments on an unconfigured node are left behind
	assert.ErrorContains(t, checkStaleDeployments(nil, newNode(map[string]any{"db": "v1"}), deployed("db")), "still provisioned: db")
}
