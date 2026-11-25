package config

import (
	//	"fmt"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resolveConfigFromPath(t *testing.T, path string) ([]byte, error) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return resolveConfig(f, filepath.Dir(path))
}

func TestConfigIncludes_Simple(t *testing.T) {
	dir := t.TempDir()

	agentYAML := `
listen_address: 127.0.0.1
listen_port: 12345
`
	if err := os.WriteFile(filepath.Join(dir, "agent.yaml"), []byte(agentYAML), 0644); err != nil {
		t.Fatal(err)
	}

	mainYAML := `
data_path: ./test_data
agent: !include agent.yaml
`
	mainPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(mainPath, []byte(mainYAML), 0644); err != nil {
		t.Fatal(err)
	}

	resolved, err := resolveConfigFromPath(t, mainPath)
	if err != nil {
		t.Fatalf("resolveIncludes failed: %v", err)
	}
	config, err := InitFromBuffer(string(resolved))
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, config.DataPath, "./test_data")
	assert.Equal(t, config.Agent.ListenAddress, "127.0.0.1")
	assert.Equal(t, config.Agent.ListenPort, 12345)
}

func TestConfigIncludes_Nested(t *testing.T) {
	dir := t.TempDir()
	subdir := filepath.Join(dir, "sub")
	if err := os.Mkdir(subdir, 0755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(subdir, "namespace.yaml"), []byte("realm-test\n"), 0644); err != nil {
		t.Fatal(err)
	}

	agentYAML := `
listen_port: 12345
containerd_namespace: !include sub/namespace.yaml
`
	if err := os.WriteFile(filepath.Join(dir, "agent.yaml"), []byte(agentYAML), 0644); err != nil {
		t.Fatal(err)
	}

	mainYAML := `agent: !include agent.yaml`
	mainPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(mainPath, []byte(mainYAML), 0644); err != nil {
		t.Fatal(err)
	}

	resolved, err := resolveConfigFromPath(t, mainPath)
	if err != nil {
		t.Fatalf("resolveIncludes failed: %v", err)
	}
	config, err := InitFromBuffer(string(resolved))
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, config.Agent.ContainerdNamespace, "realm-test")
	assert.Equal(t, config.Agent.ListenPort, 12345)
}

func TestConfigIncludes_MissingFile(t *testing.T) {
	dir := t.TempDir()

	mainYAML := `agent: !include nonexistent.yaml
`
	mainPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(mainPath, []byte(mainYAML), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := resolveConfigFromPath(t, mainPath)

	require.NotNil(t, err)
}

func TestConfigIncludes_NoIncludes(t *testing.T) {
	dir := t.TempDir()

	mainYAML := `
data_path: ./another_test
agent:
    listen_port: 12346
`
	mainPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(mainPath, []byte(mainYAML), 0644); err != nil {
		t.Fatal(err)
	}

	resolved, err := resolveConfigFromPath(t, mainPath)
	if err != nil {
		t.Fatalf("resolveIncludes failed: %v", err)
	}
	config, err := InitFromBuffer(string(resolved))
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, config.DataPath, "./another_test")
	assert.Equal(t, config.Agent.ListenPort, 12346)
}

func TestConfig_EnvVars(t *testing.T) {
	os.Setenv("TEST_REALM_LISTEN_PORT", "202123")
	yaml := `
agent:
    listen_port: ${TEST_REALM_LISTEN_PORT}
`
	config, err := readConfigFromReader(bytes.NewBuffer([]byte(yaml)))
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, config.Agent.ListenPort, 202123)
}

func TestConfig_EnvVarsInCommentIgnored(t *testing.T) {
	os.Unsetenv("TEST_REALM_UNSET_VAR")
	os.Setenv("TEST_REALM_LISTEN_PORT", "202123")
	yaml := `
agent:
    listen_port: ${TEST_REALM_LISTEN_PORT}
    # listen_address: ${TEST_REALM_UNSET_VAR}
`
	config, err := readConfigFromReader(bytes.NewBuffer([]byte(yaml)))
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, config.Agent.ListenPort, 202123)
}

func TestConfig_EnvVarsEscapedDollar(t *testing.T) {
	t.Setenv("TEST_REALM_LISTEN_ADDRESS", "127.0.0.1")
	yaml := `
agent:
    listen_address: ${TEST_REALM_LISTEN_ADDRESS}
    containerd_namespace: a$$1b$${TEST_REALM_LISTEN_ADDRESS}$$
`
	config, err := readConfigFromReader(bytes.NewBuffer([]byte(yaml)))
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", config.Agent.ListenAddress)
	assert.Equal(t, "a$1b${TEST_REALM_LISTEN_ADDRESS}$", config.Agent.ContainerdNamespace)
}

func TestConfig_DotEnv(t *testing.T) {
	os.Unsetenv("TEST_REALM_DOTENV_PORT")
	t.Setenv("TEST_REALM_DOTENV_DATA_PATH", "./from_env")
	dir := t.TempDir()

	dotEnv := `
TEST_REALM_DOTENV_PORT=12347
TEST_REALM_DOTENV_DATA_PATH=./from_dotenv
`
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotEnv), 0644); err != nil {
		t.Fatal(err)
	}

	mainYAML := `
data_path: ${TEST_REALM_DOTENV_DATA_PATH}
agent:
    listen_port: ${TEST_REALM_DOTENV_PORT}
`
	mainPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(mainPath, []byte(mainYAML), 0644); err != nil {
		t.Fatal(err)
	}

	resolved, err := resolveConfigFromPath(t, mainPath)
	require.NoError(t, err)
	config, err := InitFromBuffer(string(resolved))
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, 12347, config.Agent.ListenPort)
	assert.Equal(t, "./from_env", config.DataPath)
}

func TestConfigIncludes_EnvVars(t *testing.T) {
	os.Unsetenv("TEST_REALM_INCLUDE_DOTENV_PORT")
	os.Unsetenv("TEST_REALM_INCLUDE_UNSET_VAR")
	t.Setenv("TEST_REALM_INCLUDE_ADDRESS", "127.0.0.1")
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("TEST_REALM_INCLUDE_DOTENV_PORT=12348\n"), 0644); err != nil {
		t.Fatal(err)
	}

	agentYAML := `
listen_address: ${TEST_REALM_INCLUDE_ADDRESS}
listen_port: ${TEST_REALM_INCLUDE_DOTENV_PORT}
`
	if err := os.WriteFile(filepath.Join(dir, "agent.yaml"), []byte(agentYAML), 0644); err != nil {
		t.Fatal(err)
	}

	mainPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(mainPath, []byte("agent: !include agent.yaml\n"), 0644); err != nil {
		t.Fatal(err)
	}

	resolved, err := resolveConfigFromPath(t, mainPath)
	require.NoError(t, err)
	config, err := InitFromBuffer(string(resolved))
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, "127.0.0.1", config.Agent.ListenAddress)
	assert.Equal(t, 12348, config.Agent.ListenPort)

	if err := os.WriteFile(filepath.Join(dir, "agent.yaml"), []byte("listen_address: ${TEST_REALM_INCLUDE_UNSET_VAR}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err = resolveConfigFromPath(t, mainPath)
	require.ErrorContains(t, err, "TEST_REALM_INCLUDE_UNSET_VAR")
}

func TestAgentListenSocket(t *testing.T) {
	config, err := InitFromBuffer(`
agent:
  listen_socket: /run/realm/agent.sock
`)
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, "/run/realm/agent.sock", config.Agent.ListenSocket)
}

func TestAgentListenSocketDisabledByDefault(t *testing.T) {
	config, err := InitFromBuffer("data_path: ./test_data\n")
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Empty(t, config.Agent.ListenSocket)
}

func TestAgentDisableTCP(t *testing.T) {
	config, err := InitFromBuffer(`
agent:
  listen_socket: /run/realm/agent.sock
  disable_tcp: true
`)
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.True(t, config.Agent.DisableTCP)
}

func TestAgentDisableTCPDisabledByDefault(t *testing.T) {
	config, err := InitFromBuffer("data_path: ./test_data\n")
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.False(t, config.Agent.DisableTCP)
}

func TestAgentDisableTCPRequiresSocket(t *testing.T) {
	_, err := InitFromBuffer(`
agent:
  disable_tcp: true
`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "agent.listen_socket")
}

func TestAgentListenSocketGroupDefault(t *testing.T) {
	config, err := InitFromBuffer("data_path: ./test_data\n")
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, "realm", config.Agent.ListenSocketGroup)
}

func TestAgentListenSocketGroup(t *testing.T) {
	config, err := InitFromBuffer(`
agent:
  listen_socket: /run/realm/agent.sock
  listen_socket_group: devs
`)
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Equal(t, "devs", config.Agent.ListenSocketGroup)
}

func TestAgentListenSocketGroupCanBeDisabled(t *testing.T) {
	config, err := InitFromBuffer(`
agent:
  listen_socket: /run/realm/agent.sock
  listen_socket_group: ""
`)
	require.NoError(t, err)
	require.NotNil(t, config)
	assert.Empty(t, config.Agent.ListenSocketGroup, "an empty group leaves the socket alone")
}

func TestConfigJSON_File(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REALM_TEST_NS", "realm-json")

	mainJSON := `{
  "data_path": "./test_data",
  "agent": {
    "listen_address": "127.0.0.1",
    "listen_port": 12345,
    "containerd_namespace": "${REALM_TEST_NS}"
  }
}`
	mainPath := filepath.Join(dir, "config.json")
	require.NoError(t, os.WriteFile(mainPath, []byte(mainJSON), 0644))

	config, err := Init(&mainPath)
	require.NoError(t, err)
	assert.Equal(t, "./test_data", config.DataPath)
	assert.Equal(t, "127.0.0.1", config.Agent.ListenAddress)
	assert.Equal(t, 12345, config.Agent.ListenPort)
	assert.Equal(t, "realm-json", config.Agent.ContainerdNamespace)
}

func TestConfigJSON_DefaultDiscovery(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"data_path": "./from_json"}`), 0644))
	t.Chdir(dir)

	assert.Equal(t, filepath.Join(dir, "config.json"), findConfigFile(""))
}
