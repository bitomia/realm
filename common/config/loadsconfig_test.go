package config

import (
	"bytes"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bitomia/realm/common"
)

type stubNodeDriver struct {
	common.NodeDriver
	id common.NodeDriverID
}

func (d *stubNodeDriver) ID() common.NodeDriverID { return d.id }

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
		viper.Reset()
	})
	ResetNodesConfig()
	ResetJobsConfig()
	ResetLoadsConfig()
	viper.Reset()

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
