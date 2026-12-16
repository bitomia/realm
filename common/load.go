package common

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/bitomia/realm/internal/graph"
)

type Hash [32]byte
type LoadChain []*Load

type LoadConfig struct {
	Name           string       `json:"name"`
	Description    string       `json:"description,omitempty"`
	Tags           []string     `json:"tags,omitempty"`
	Node           string       `json:"node"`
	DependsOn      []string     `json:"depends_on"`
	DependsOnJobs  []string     `json:"depends_on_jobs,omitempty" config:"-"`
	Driver         LoadDriverID `json:"driver"`
	DriverConfig   any          `json:"driver_config"`
	StartChainHash string       `json:"start_chain_hash"`
	StopChainHash  string       `json:"stop_chain_hash"`
	JobsHash       string       `json:"jobs_hash,omitempty"`
}

// Hash returns a hash of the config which does not depend on how its driver
// config is held: a typed struct and the map decoded from its JSON hash the same
func (c LoadConfig) Hash() Hash {
	data, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	// Round trip through a generic value so map keys are sorted on the final marshal
	var canonical any
	if err := json.Unmarshal(data, &canonical); err != nil {
		panic(err)
	}
	if data, err = json.Marshal(canonical); err != nil {
		panic(err)
	}
	return sha256.Sum256(data)
}

type Load struct {
	Name          string
	Description   string
	Tags          []string
	Node          *Node
	DependsOn     []*Load
	DependsOnJobs []*Job
	Driver        LoadDriver
	StartChain    LoadChain
	StopChain     LoadChain
}

func (l *Load) GetDependencies() ([]string, []string) {
	loads := make([]string, len(l.DependsOn))
	for i, dep := range l.DependsOn {
		loads[i] = dep.Name
	}
	jobs := make([]string, len(l.DependsOnJobs))
	for i, dep := range l.DependsOnJobs {
		jobs[i] = dep.Name
	}
	return loads, jobs
}

func (l *Load) baseConfig() LoadConfig {
	var nodeName string
	if l.Node != nil {
		nodeName = l.Node.Name
	}

	loads, jobs := l.GetDependencies()
	return LoadConfig{
		Name:          l.Name,
		Description:   l.Description,
		Tags:          l.Tags,
		Node:          nodeName,
		Driver:        l.Driver.ID(),
		DriverConfig:  l.Driver.Config().DriverConfig,
		DependsOn:     loads,
		DependsOnJobs: jobs,
	}
}

func (l *Load) GetConfig() LoadConfig {
	cfg := l.baseConfig()

	startChainHash := l.StartChain.Hash()
	stopChainHash := l.StopChain.Hash()
	cfg.StartChainHash = base64.StdEncoding.EncodeToString(startChainHash[:])
	cfg.StopChainHash = base64.StdEncoding.EncodeToString(stopChainHash[:])
	if len(l.DependsOnJobs) > 0 {
		jobsHash := l.jobsHash()
		cfg.JobsHash = base64.StdEncoding.EncodeToString(jobsHash[:])
	}

	return cfg
}

// jobsHash combines the hashes of the jobs the load depends on, so a change on
// any of them changes the load config
func (l *Load) jobsHash() Hash {
	var combined []byte
	for _, job := range l.DependsOnJobs {
		h := job.Hash()
		combined = append(combined, h[:]...)
	}
	return sha256.Sum256(combined)
}

func (l *Load) MarshalJSON() ([]byte, error) {
	return json.Marshal(l.GetConfig())
}

func (l *Load) UnmarshalJSON(data []byte) error {
	aux := LoadConfig{}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	driver, err := BuildLoadDriver(LoadDriverConfig{Driver: aux.Driver, DriverConfig: aux.DriverConfig})
	if err != nil {
		return err
	}
	l.Name = aux.Name
	l.Description = aux.Description
	l.Tags = aux.Tags
	l.Driver = driver

	// Node, DependsOn and DependsOnJobs hold placeholders with only their names
	// because actual references require the full configuration
	l.Node = nil
	if aux.Node != "" {
		l.Node = &Node{Name: aux.Node}
	}
	l.DependsOn = make([]*Load, len(aux.DependsOn))
	for i, dep := range aux.DependsOn {
		l.DependsOn[i] = &Load{Name: dep}
	}
	l.DependsOnJobs = make([]*Job, len(aux.DependsOnJobs))
	for i, dep := range aux.DependsOnJobs {
		l.DependsOnJobs[i] = &Job{Name: dep}
	}

	return nil
}

// ResolveReferences replaces the Node, DependsOn and DependsOnJobs entries of
// the load with the nodes, loads and jobs of the same name
func (l *Load) ResolveReferences(nodes map[string]*Node, loads map[string]*Load, jobs map[string]*Job) error {
	if l.Node != nil {
		node, exists := nodes[l.Node.Name]
		if !exists {
			return fmt.Errorf("node '%s' referenced by load '%s' does not exist", l.Node.Name, l.Name)
		}
		l.Node = node
	}

	for i, dep := range l.DependsOn {
		load, exists := loads[dep.Name]
		if !exists {
			return fmt.Errorf("load '%s' referenced as dependency by load '%s' does not exist", dep.Name, l.Name)
		}
		l.DependsOn[i] = load
	}

	placeholders := l.DependsOnJobs
	l.DependsOnJobs = make([]*Job, 0, len(placeholders))
	for _, dep := range placeholders {
		job, exists := jobs[dep.Name]
		if !exists {
			return fmt.Errorf("job '%s' referenced as dependency by load '%s' does not exist", dep.Name, l.Name)
		}
		if !slices.Contains(l.DependsOnJobs, job) {
			l.DependsOnJobs = append(l.DependsOnJobs, job)
		}
	}

	return nil
}

func (l *Load) UpdateLoadChains(configGraph *graph.Graph, loadsMap map[string]*Load) error {
	adjacencyMap := configGraph.AdjacencyMap()
	if _, exists := adjacencyMap[l.Name]; !exists {
		return fmt.Errorf("failed to build chains for load %s: load not in graph", l.Name)
	}

	// Build start chain with a post-order DFS
	l.StartChain = LoadChain{}
	visited := make(map[string]bool)
	var visit func(name string)
	visit = func(name string) {
		if visited[name] {
			return
		}
		visited[name] = true
		// Dependencies are visited sorted by name to keep chains and hashes deterministic
		for _, dep := range slices.Sorted(maps.Keys(adjacencyMap[name])) {
			visit(dep)
		}
		if load, exists := loadsMap[name]; exists {
			l.StartChain = append(l.StartChain, load)
		}
	}
	visit(l.Name)

	// Dependents shall be stopped before their dependencies
	l.StopChain = slices.Clone(l.StartChain)
	slices.Reverse(l.StopChain)

	return nil
}

// Hash loads in order
// Order is important that's why it receives an array of loads
func (chain LoadChain) Hash() Hash {
	var hashes [][32]byte
	for _, l := range chain {
		hashes = append(hashes, l.baseConfig().Hash())
	}

	var combined []byte
	for _, h := range hashes {
		combined = append(combined, h[:]...)
	}

	return sha256.Sum256(combined)
}
