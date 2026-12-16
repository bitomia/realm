package config

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bitomia/realm/common"
)

type stubNodeDriver struct {
	common.NodeDriver
	id common.NodeDriverID
}

func (d *stubNodeDriver) ID() common.NodeDriverID { return d.id }

func (d *stubNodeDriver) Config() common.NodeDriverConfig {
	return common.NodeDriverConfig{Driver: d.id}
}

func (d *stubNodeDriver) Info() (common.NodeDriverInfo, error) {
	return common.NodeDriverInfo{
		ID: d.id,
		New: func(common.NodeContext, *any) (common.NodeDriver, error) {
			return &stubNodeDriver{id: d.id}, nil
		},
	}, nil
}

type stubLoadDriver struct {
	common.LoadDriver
	id common.LoadDriverID
}

func (d *stubLoadDriver) ID() common.LoadDriverID { return d.id }

func (d *stubLoadDriver) Info() common.LoadDriverInfo {
	return common.LoadDriverInfo{
		ID:  d.id,
		New: func(config any) (common.LoadDriver, error) { return &stubLoadDriver{id: d.id}, nil },
	}
}

func (d *stubLoadDriver) Config() common.LoadDriverConfig {
	return common.LoadDriverConfig{Driver: d.id}
}

func readStubConfig(t *testing.T, yaml string) (*Config, error) {
	t.Helper()
	common.SetNodeContextBuilder(func(nodeName string) common.NodeContext {
		return common.NodeContext{NodeName: nodeName}
	})
	require.NoError(t, common.RegisterNodeDriver(&stubNodeDriver{id: "stub-node"}))
	require.NoError(t, common.RegisterLoadDriver(&stubLoadDriver{id: "stub-load"}))
	require.NoError(t, common.RegisterJobDriver(&stubJobDriver{id: "stub-job"}))
	t.Cleanup(func() {
		_ = common.UnregisterNodeDriver("stub-node")
		_ = common.UnregisterLoadDriver("stub-load")
		_ = common.UnregisterJobDriver("stub-job")
		ResetNodesConfig()
		ResetJobsConfig()
		ResetLoadsConfig()
	})
	ResetNodesConfig()
	ResetJobsConfig()
	ResetLoadsConfig()

	return readConfigFromReader(bytes.NewBufferString(yaml))
}

func TestLoadsDependOnJobs(t *testing.T) {
	cfg, err := readStubConfig(t, `
nodes:
  lab1:
    url: http://lab1:9000
    driver: stub-node
jobs:
  migrate:
    node: lab1
    driver: stub-job
  seed:
    node: lab1
    driver: stub-job
loads:
  db:
    node: lab1
    driver: stub-load
    depends_on: migrate
  api:
    node: lab1
    driver: stub-load
    depends_on: [db, seed]
`)
	require.NoError(t, err)

	loads := cfg.GetLoads()
	db, api := loads["db"], loads["api"]
	assert.Empty(t, db.DependsOn)
	assert.Equal(t, []*common.Job{cfg.GetJob("migrate")}, db.DependsOnJobs)
	assert.Equal(t, []*common.Load{db}, api.DependsOn)
	assert.Equal(t, []*common.Job{cfg.GetJob("seed")}, api.DependsOnJobs)
	loadDeps, jobDeps := api.GetDependencies()
	assert.Equal(t, []string{"db"}, loadDeps)
	assert.Equal(t, []string{"seed"}, jobDeps)
	assert.Equal(t, []string{"db"}, api.GetConfig().DependsOn)
	assert.Equal(t, []string{"seed"}, api.GetConfig().DependsOnJobs)
	// Jobs are not part of the loads graph
	assert.Equal(t, common.LoadChain{db, api}, api.StartChain)
}

func TestLoadDependsOnJobsRejectedInConfig(t *testing.T) {
	_, err := readStubConfig(t, `
nodes:
  lab1:
    url: http://lab1:9000
    driver: stub-node
jobs:
  migrate:
    node: lab1
    driver: stub-job
loads:
  api:
    node: lab1
    driver: stub-load
    depends_on_jobs: [migrate]
`)
	assert.ErrorContains(t, err, "has invalid keys: depends_on_jobs")
}

func TestWithLoadDependsOnJobs(t *testing.T) {
	cfg, err := readStubConfig(t, `
nodes:
  lab1:
    url: http://lab1:9000
    driver: stub-node
jobs:
  migrate:
    node: lab1
    driver: stub-job
loads:
  db:
    node: lab1
    driver: stub-load
`)
	require.NoError(t, err)

	var load common.LoadConfig
	payload := `{"name":"api","node":"lab1","driver":"stub-load","depends_on":["db"],"depends_on_jobs":["migrate"]}`
	require.NoError(t, json.Unmarshal([]byte(payload), &load))

	newCfg, err := cfg.WithLoad("api", load)
	require.NoError(t, err)
	api := newCfg.GetLoads()["api"]
	assert.Equal(t, []string{"db"}, api.GetConfig().DependsOn)
	assert.Equal(t, []string{"migrate"}, api.GetConfig().DependsOnJobs)

	// The dependencies survive later rebuilds
	newCfg, err = newCfg.WithLoad("web", common.LoadConfig{Node: "lab1", Driver: "stub-load"})
	require.NoError(t, err)
	assert.Equal(t, []string{"migrate"}, newCfg.GetLoads()["api"].GetConfig().DependsOnJobs)
}

func TestCommaSeparatedTagsAreTrimmed(t *testing.T) {
	cfg, err := readStubConfig(t, `
nodes:
  lab1:
    tags: movida, test,
    url: http://lab1:9000
    driver: stub-node
`)
	require.NoError(t, err)
	assert.Equal(t, []string{"movida", "test"}, cfg.GetNodes()["lab1"].Tags)
}

func TestDescriptionAndTagsRoundTrip(t *testing.T) {
	cfg, err := readStubConfig(t, `
nodes:
  lab1:
    description: lab node
    tags: [lab, edge]
    url: http://lab1:9000
    driver: stub-node
jobs:
  migrate:
    description: migrate db
    tags: [db]
    node: lab1
    driver: stub-job
loads:
  db:
    description: database
    tags: [db, stateful]
    node: lab1
    driver: stub-load
`)
	require.NoError(t, err)

	node := cfg.GetNodes()["lab1"]
	assert.Equal(t, "lab node", node.Description)
	assert.Equal(t, []string{"lab", "edge"}, node.Tags)
	data, err := json.Marshal(node)
	require.NoError(t, err)
	var decodedNode common.Node
	require.NoError(t, json.Unmarshal(data, &decodedNode))
	assert.Equal(t, node.Description, decodedNode.Description)
	assert.Equal(t, node.Tags, decodedNode.Tags)

	job := cfg.GetJob("migrate")
	assert.Equal(t, "migrate db", job.Description)
	assert.Equal(t, []string{"db"}, job.Tags)
	data, err = json.Marshal(job)
	require.NoError(t, err)
	var decodedJob common.Job
	require.NoError(t, json.Unmarshal(data, &decodedJob))
	assert.Equal(t, job.Description, decodedJob.Description)
	assert.Equal(t, job.Tags, decodedJob.Tags)

	load := cfg.GetLoads()["db"]
	assert.Equal(t, "database", load.Description)
	assert.Equal(t, []string{"db", "stateful"}, load.Tags)
	data, err = json.Marshal(load)
	require.NoError(t, err)
	var decodedLoad common.Load
	require.NoError(t, json.Unmarshal(data, &decodedLoad))
	assert.Equal(t, load.Description, decodedLoad.Description)
	assert.Equal(t, load.Tags, decodedLoad.Tags)
	var decodedLoadConfig common.LoadConfig
	require.NoError(t, json.Unmarshal(data, &decodedLoadConfig))
	assert.Equal(t, load.GetConfig().Hash(), decodedLoadConfig.Hash())
}

func TestLoadsDependOnAmbiguousName(t *testing.T) {
	_, err := readStubConfig(t, `
nodes:
  lab1:
    url: http://lab1:9000
    driver: stub-node
jobs:
  db:
    node: lab1
    driver: stub-job
loads:
  db:
    node: lab1
    driver: stub-load
  api:
    node: lab1
    driver: stub-load
    depends_on: db
`)
	assert.ErrorContains(t, err, "dependency 'db' of load 'api' is ambiguous")
}
