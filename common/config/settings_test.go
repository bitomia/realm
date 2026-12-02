package config

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const settingsYAML = `
agent:
  log_format: json
nodes:
  LabOne:
    url: http://lab:9000
    driver: linux
    driver_config:
      environment:
        FOO_Bar: baz
`

func TestUnmarshalConfigDefaults(t *testing.T) {
	cfg, err := unmarshalConfigHandler(nil)
	require.NoError(t, err)

	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, 9000, cfg.Agent.ListenPort)
	assert.Equal(t, "0.0.0.0", cfg.Agent.ListenAddress)
	assert.Equal(t, "text", cfg.Agent.LogFormat)
	assert.False(t, cfg.dataPathSet)
}

func TestUnmarshalConfigFileOverridesDefaults(t *testing.T) {
	cfg, err := unmarshalConfigHandler(bytes.NewBufferString(settingsYAML))
	require.NoError(t, err)

	assert.Equal(t, "json", cfg.Agent.LogFormat)
	assert.Equal(t, 9000, cfg.Agent.ListenPort, "sibling defaults survive the merge")
}

func TestUnmarshalConfigEnvOverrides(t *testing.T) {
	t.Setenv("REALM_AGENT_LISTEN_PORT", "1234")
	t.Setenv("REALM_AGENT_LOG_FORMAT", "text")
	t.Setenv("REALM_NODES_LABONE_URL", "http://env:1")
	t.Setenv("REALM_AGENT_DISABLE_TCP", "true")
	t.Setenv("REALM_AGENT_LISTEN_SOCKET", "/run/realm.sock")
	t.Setenv("REALM_AGENT_VOLUMES_POOL", "")

	cfg, err := unmarshalConfigHandler(bytes.NewBufferString(settingsYAML))
	require.NoError(t, err)

	assert.Equal(t, 1234, cfg.Agent.ListenPort, "env over default")
	assert.Equal(t, "text", cfg.Agent.LogFormat, "env over file")
	assert.Equal(t, "http://env:1", cfg.Nodes["LabOne"].Url, "env over any file key")
	assert.True(t, cfg.Agent.DisableTCP, "env values are weakly typed")
	assert.Empty(t, cfg.Agent.ListenSocket, "env only overrides keys with a default or file value")
	assert.Equal(t, "realm_volumes", cfg.Agent.VolumesPool, "empty env is ignored")
}

func TestUnmarshalConfigKeepsKeyCase(t *testing.T) {
	cfg, err := unmarshalConfigHandler(bytes.NewBufferString(settingsYAML))
	require.NoError(t, err)

	require.Contains(t, cfg.Nodes, "LabOne")
	driverConfig := (*cfg.Nodes["LabOne"].DriverConfig).(map[string]any)
	assert.Equal(t, map[string]any{"FOO_Bar": "baz"}, driverConfig["environment"])
}

func TestUnmarshalConfigDataPathSet(t *testing.T) {
	cfg, err := unmarshalConfigHandler(bytes.NewBufferString("data_path: /tmp/realm\n"))
	require.NoError(t, err)
	assert.True(t, cfg.dataPathSet)
	assert.Equal(t, "/tmp/realm", cfg.DataPath)

	t.Setenv("REALM_DATA_PATH", "/srv/realm")
	cfg, err = unmarshalConfigHandler(nil)
	require.NoError(t, err)
	assert.True(t, cfg.dataPathSet)
	assert.Equal(t, "/srv/realm", cfg.DataPath)
}

func TestUnmarshalConfigRejectsUnknownKeys(t *testing.T) {
	_, err := unmarshalConfigHandler(bytes.NewBufferString("agent:\n  listen_prot: 9000\n"))
	assert.ErrorContains(t, err, "listen_prot")
}
