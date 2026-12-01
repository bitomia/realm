package golang

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/common/config"
	"github.com/bitomia/realm/common/dto"
)

// LoadResultHandler is called after an operation has been run on a load,
// with the error returned by the operation if any.
type LoadResultHandler func(load *common.Load, err error)

// LoadState is the deployment state of a configured load.
type LoadState struct {
	Load           *common.Load
	Err            error
	Provisioned    bool
	Status         common.DeploymentStatus
	ContainerNames []string
	IPAddresses    []string
}

// LoadsDependency is an edge of the loads dependency graph.
type LoadsDependency struct {
	From string
	To   string
}

func (c *Client) StartLoad(load *common.Load) error {
	_, _, err := c.doRequest("POST", load.Node.Url, fmt.Sprintf("/loads/%s/start", load.Name), nil, requestTimeout)
	return err
}

func (c *Client) StopLoad(load *common.Load) error {
	_, _, err := c.doRequest("POST", load.Node.Url, fmt.Sprintf("/loads/%s/stop", load.Name), nil, requestTimeout)
	return err
}

func (c *Client) KillLoad(load *common.Load) error {
	_, _, err := c.doRequest("POST", load.Node.Url, fmt.Sprintf("/loads/%s/kill", load.Name), nil, requestTimeout)
	return err
}

func (c *Client) GetLoadsDeployments(nodeUrl string) (dto.LoadsDeployments, error) {
	body, _, err := c.doRequest("GET", nodeUrl, "/loads", nil, requestTimeout)
	if err != nil {
		return nil, err
	}

	var loadDeployments dto.LoadsDeployments
	if err := json.Unmarshal(body, &loadDeployments); err != nil {
		return nil, fmt.Errorf("failed to parse response: %v", err)
	}

	return loadDeployments, nil
}

func (c *Client) streamLoadOutput(load *common.Load, output string, w io.Writer) error {
	resp, err := c.doStreamRequest("GET", load.Node.Url, fmt.Sprintf("/loads/%s/%s", load.Name, output), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if _, err := io.Copy(w, resp.Body); err != nil {
		return fmt.Errorf("failed to stream %s: %v", output, err)
	}
	return nil
}

// ProvisionLoad provisions the load as held by the config loaded on the node.
func (c *Client) ProvisionLoad(node *common.Node, loadName string) error {
	_, _, err := c.doRequest("POST", node.Url, fmt.Sprintf("/loads/%s/provision", loadName), nil, requestTimeout)
	return err
}

func (c *Client) DeprovisionLoad(node *common.Node, loadName string) error {
	_, _, err := c.doRequest("POST", node.Url, fmt.Sprintf("/loads/%s/deprovision", loadName), nil, requestTimeout)
	return err
}

// StartLoads starts the given loads following their start chains.
func (c *Client) StartLoads(loads map[string]*common.Load, handle LoadResultHandler) {
	executedJobs := make(map[string]bool)
	runLoads(StartOrder(loads), func(l *common.Load) error {
		if err := c.runJobDependencies(l, executedJobs); err != nil {
			return err
		}
		return c.StartLoad(l)
	}, handle)
}

// StopLoads stops the given loads following their stop chains.
func (c *Client) StopLoads(loads map[string]*common.Load, handle LoadResultHandler) {
	runLoads(StopOrder(loads), c.StopLoad, handle)
}

// KillLoads kills the given loads following their stop chains.
func (c *Client) KillLoads(loads map[string]*common.Load, handle LoadResultHandler) {
	runLoads(StopOrder(loads), c.KillLoad, handle)
}

// StartOrder returns the given loads and their dependencies in start order.
func StartOrder(loads map[string]*common.Load) []*common.Load {
	var order []*common.Load
	added := make(map[string]bool)
	for _, name := range slices.Sorted(maps.Keys(loads)) {
		for _, l := range loads[name].StartChain {
			if added[l.Name] {
				continue
			}
			added[l.Name] = true
			order = append(order, l)
		}
	}
	return order
}

// StopOrder returns the given loads and their dependencies in stop order.
func StopOrder(loads map[string]*common.Load) []*common.Load {
	order := StartOrder(loads)
	slices.Reverse(order)
	return order
}

func runLoads(loads []*common.Load, operation func(*common.Load) error, handle LoadResultHandler) {
	for _, l := range loads {
		handle(l, operation(l))
	}
}

// GetLoadsStates returns the deployment state of the given loads.
func (c *Client) GetLoadsStates(loads map[string]*common.Load) []LoadState {
	type nodeDeployments struct {
		byLoad map[string]dto.LoadsDeployments
		err    error
	}
	nodes := make(map[string]nodeDeployments)

	states := make([]LoadState, 0, len(loads))
	for _, name := range slices.Sorted(maps.Keys(loads)) {
		load := loads[name]

		node, exists := nodes[load.Node.Url]
		if !exists {
			deployments, err := c.GetLoadsDeployments(load.Node.Url)
			node = nodeDeployments{byLoad: make(map[string]dto.LoadsDeployments), err: err}
			for _, d := range deployments {
				node.byLoad[d.LoadName] = append(node.byLoad[d.LoadName], d)
			}
			nodes[load.Node.Url] = node
		}

		state := LoadState{Load: load, Err: node.err}
		if deployments, exists := node.byLoad[load.Name]; exists {
			state.Provisioned = true
			for _, d := range deployments {
				name, ip := containerInfo(d)
				if name != "" {
					state.ContainerNames = append(state.ContainerNames, name)
				}
				if ip != "" {
					state.IPAddresses = append(state.IPAddresses, ip)
				}
				state.Status = d.DeploymentStatus
			}
		}
		states = append(states, state)
	}
	return states
}

// containerInfo extracts the container name and IP address from the metadata
// of a container deployment. The IP is empty when the container has no bridge
// network.
func containerInfo(d dto.LoadDeployment) (name string, ip string) {
	if d.Driver != "container" || d.Metadata == nil {
		return "", ""
	}
	metadataBytes, err := json.Marshal(d.Metadata)
	if err != nil {
		return "", ""
	}
	var metadata struct {
		ContainerName string `json:"container_name"`
		IPAddress     string `json:"ip_address"`
	}
	if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
		return "", ""
	}
	return metadata.ContainerName, metadata.IPAddress
}

// LoadsDependencies returns the edges of the loads dependency graph.
func LoadsDependencies(cfg *config.Config) ([]LoadsDependency, error) {
	adjacencyMap, err := cfg.GetLoadsGraph().AdjacencyMap()
	if err != nil {
		return nil, err
	}

	var dependencies []LoadsDependency
	for _, from := range slices.Sorted(maps.Keys(adjacencyMap)) {
		adjacencies := adjacencyMap[from]
		if len(adjacencies) == 0 {
			dependencies = append(dependencies, LoadsDependency{From: from})
			continue
		}
		for _, to := range slices.Sorted(maps.Keys(adjacencies)) {
			dependencies = append(dependencies, LoadsDependency{From: from, To: to})
		}
	}
	return dependencies, nil
}

func (c *Client) StreamLoadStdout(load *common.Load, w io.Writer) error {
	return c.streamLoadOutput(load, "stdout", w)
}

func (c *Client) StreamLoadStderr(load *common.Load, w io.Writer) error {
	return c.streamLoadOutput(load, "stderr", w)
}
