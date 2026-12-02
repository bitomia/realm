package podman

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentConfig "github.com/bitomia/realm/agent/config"
	"github.com/bitomia/realm/agent/db"
	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/common/config"
)

// Set REALM_TEST_PODMAN_SOCK to a podman API socket to run the lifecycle test.
// Start one with: podman system service --time=0 unix:///tmp/podman.sock
const testSockEnv = "REALM_TEST_PODMAN_SOCK"

func TestMain(m *testing.M) {
	dataPath, err := os.MkdirTemp("", "realm-podman-test-")
	if err != nil {
		panic(err)
	}

	cfg, err := config.InitFromBuffer(fmt.Sprintf("data_path: %s\n", dataPath))
	if err != nil {
		panic(err)
	}
	agentConfig.Set(cfg)

	code := m.Run()
	_ = os.RemoveAll(dataPath)
	os.Exit(code)
}

func ptr[T any](v T) *T {
	return &v
}

func TestNewPodmanDriver(t *testing.T) {
	_, err := NewPodmanDriver(map[string]any{})
	assert.ErrorContains(t, err, "image not specified")

	_, err = NewPodmanDriver(map[string]any{"image": "alpine", "network_mode": "nat"})
	assert.ErrorContains(t, err, "invalid network_mode")

	_, err = NewPodmanDriver(map[string]any{"image": "alpine", "network_mode": "host", "networks": []any{"realm"}})
	assert.ErrorContains(t, err, "cannot be combined with networks")

	_, err = NewPodmanDriver(map[string]any{"image": "alpine", "volumes": []any{map[string]any{"type": "bind", "target": "/data"}}})
	assert.ErrorContains(t, err, "requires a source")

	_, err = NewPodmanDriver(map[string]any{"image": "alpine", "volumes": []any{"data"}})
	assert.ErrorContains(t, err, "target must be an absolute path")

	_, err = NewPodmanDriver(map[string]any{"image": "alpine", "cpus": 0.5, "cpu_quota": 1000})
	assert.ErrorContains(t, err, "cpus cannot be combined")

	_, err = NewPodmanDriver(map[string]any{"image": "alpine", "enviroment": []any{"A=1"}})
	assert.ErrorContains(t, err, "enviroment")

	d, err := NewPodmanDriver(map[string]any{"image": "alpine", "networks": []any{"realm"}})
	require.NoError(t, err)
	assert.Equal(t, PodmanDriverID, d.ID())

	cfg := d.Config()
	assert.Equal(t, PodmanDriverID, cfg.Driver)
	assert.Equal(t, "bridge", cfg.DriverConfig.(PodmanConfig).NetworkMode)
	assert.Equal(t, DefaultSocket, cfg.DriverConfig.(PodmanConfig).Socket)

	d, err = NewPodmanDriver(map[string]any{"image": "alpine", "socket": "unix:///tmp/podman.sock"})
	require.NoError(t, err)
	assert.Equal(t, "/tmp/podman.sock", d.Config().DriverConfig.(PodmanConfig).Socket)
}

func TestDecodeComposeSyntax(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	// Short syntax, as written in a yaml config file
	d, err := NewPodmanDriver(map[string]any{
		"image":       "nginx",
		"entrypoint":  "/bin/sh -c",
		"command":     `echo "hello world" 'a b' c\ d`,
		"environment": map[string]any{"B": 2, "A": "x=y", "C": nil},
		"volumes":     []any{"/data", "cache:/cache", "./conf:/etc/nginx:ro", "~/certs:/certs"},
		"networks":    map[string]any{"front": nil, "back": map[string]any{}},
		"ports":       []any{80, "8080:80", "127.0.0.1:8443:443/tcp", "[::1]:53:53/udp", ":9000"},
		"mem_limit":   "512m",
		"cpus":        "1.5",
		"cpu_shares":  512,
	})
	require.NoError(t, err)
	c := d.Config().DriverConfig.(PodmanConfig)

	assert.Equal(t, ShellCommand{"/bin/sh", "-c"}, c.Entrypoint)
	assert.Equal(t, ShellCommand{"echo", "hello world", "a b", "c d"}, c.Command)
	assert.Equal(t, Environment{"A=x=y", "B=2", "C"}, c.Environment)
	assert.Equal(t, []VolumeMount{
		{Type: VolumeTypeVolume, Target: "/data"},
		{Type: VolumeTypeVolume, Source: "cache", Target: "/cache"},
		{Type: VolumeTypeBind, Source: "./conf", Target: "/etc/nginx", ReadOnly: true},
		{Type: VolumeTypeBind, Source: home + "/certs", Target: "/certs"},
	}, c.Volumes)
	assert.Equal(t, "bridge", c.NetworkMode)
	assert.Equal(t, Networks{"back", "front"}, c.Networks)
	assert.Equal(t, []PortMapping{
		{Target: 80, Protocol: "tcp"},
		{Target: 80, Published: 8080, Protocol: "tcp"},
		{Target: 443, Published: 8443, HostIP: "127.0.0.1", Protocol: "tcp"},
		{Target: 53, Published: 53, HostIP: "::1", Protocol: "udp"},
		{Target: 9000, Protocol: "tcp"},
	}, c.Ports)
	assert.Equal(t, ByteSize(512*1024*1024), c.MemLimit)
	assert.Equal(t, 1.5, c.Cpus)
	assert.Equal(t, uint64(512), c.CpuShares)

	// The canonical form survives a json round trip, as used for remote commands
	data, err := json.Marshal(c)
	require.NoError(t, err)
	var generic map[string]any
	require.NoError(t, json.Unmarshal(data, &generic))
	d, err = NewPodmanDriver(generic)
	require.NoError(t, err)
	assert.Equal(t, c, d.Config().DriverConfig.(PodmanConfig))

	// Long syntax
	d, err = NewPodmanDriver(map[string]any{
		"image":   "nginx",
		"volumes": []any{map[string]any{"type": "bind", "source": "/srv", "target": "/srv", "read_only": true}},
		"ports":   []any{map[string]any{"target": 80, "published": "8080", "protocol": "udp"}},
	})
	require.NoError(t, err)
	c = d.Config().DriverConfig.(PodmanConfig)
	assert.Equal(t, []VolumeMount{{Type: VolumeTypeBind, Source: "/srv", Target: "/srv", ReadOnly: true}}, c.Volumes)
	assert.Equal(t, []PortMapping{{Target: 80, Published: 8080, Protocol: "udp"}}, c.Ports)
}

func TestDecodeErrors(t *testing.T) {
	for name, config := range map[string]map[string]any{
		"unterminated quote": {"command": `echo "hi`},
		"port range":         {"ports": []any{"8000-8010:80"}},
		"bad protocol":       {"ports": []any{"80/icmp"}},
		"bad volume mode":    {"volumes": []any{"/a:/b:z"}},
		"user name":          {"user": "nobody"},
		"user with group":    {"user": "1000:docker"},
		"bad byte size":      {"mem_limit": "lots"},
		"network options":    {"networks": map[string]any{"front": map[string]any{"aliases": []any{"web"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			config["image"] = "alpine"
			_, err := NewPodmanDriver(config)
			assert.Error(t, err)
		})
	}
}

func TestBuildSpec(t *testing.T) {
	c := PodmanConfig{
		Image:       "docker.io/library/nginx",
		Environment: Environment{"A=1", "B=x=y", "C"},
		MemLimit:    64 * 1024 * 1024,
		CpuShares:   512,
		CpuQuota:    50000,
		CpuPeriod:   100000,
		Volumes: []VolumeMount{
			{Type: VolumeTypeVolume, Target: "/data"},
			{Type: VolumeTypeVolume, Source: "cache", Target: "/cache", ReadOnly: true},
			{Type: VolumeTypeBind, Source: "/opt/license", Target: "/license", ReadOnly: true},
			{Type: VolumeTypeBind, Source: "/srv", Target: "/srv"},
		},
		NetworkMode: "bridge",
		Networks:    Networks{"realm"},
		Ports: []PortMapping{
			{Target: 80, Published: 8080},
			{Target: 53, Published: 53, HostIP: "127.0.0.1", Protocol: "udp"},
		},
		WorkingDir: "/app",
	}

	spec, err := buildSpec("web-1", map[string]string{LabelLoad: "web"}, c)
	require.NoError(t, err)

	assert.Equal(t, "web-1", spec.Name)
	assert.Equal(t, "docker.io/library/nginx", spec.Image)
	assert.Equal(t, map[string]string{LabelLoad: "web"}, spec.Labels)
	assert.Equal(t, map[string]string{"A": "1", "B": "x=y", "C": ""}, spec.Env)
	assert.Equal(t, "/app", spec.WorkDir)
	assert.Equal(t, "k8s-file", spec.LogConfiguration.Driver)

	assert.Equal(t, int64(64*1024*1024), *spec.ResourceLimits.Memory.Limit)
	assert.Equal(t, uint64(512), *spec.ResourceLimits.CPU.Shares)
	assert.Equal(t, int64(50000), *spec.ResourceLimits.CPU.Quota)
	assert.Equal(t, uint64(100000), *spec.ResourceLimits.CPU.Period)

	assert.Equal(t, []specNamedVolume{
		{Dest: "/data", IsAnonymous: true},
		{Name: "cache", Dest: "/cache", Options: []string{"ro"}},
	}, spec.Volumes)
	assert.Equal(t, []specMount{
		{Type: "bind", Source: "/opt/license", Destination: "/license", Options: []string{"rbind", "ro"}},
		{Type: "bind", Source: "/srv", Destination: "/srv", Options: []string{"rbind", "rw"}},
	}, spec.Mounts)

	assert.Equal(t, "bridge", spec.NetNS.NSMode)
	assert.Contains(t, spec.Networks, "realm")
	assert.Equal(t, []specPortMapping{
		{HostPort: 8080, ContainerPort: 80, Protocol: "tcp"},
		{HostIP: "127.0.0.1", HostPort: 53, ContainerPort: 53, Protocol: "udp"},
	}, spec.PortMappings)

	assert.Nil(t, spec.Entrypoint)
	assert.Nil(t, spec.Command)
}

func TestBuildSpecCpus(t *testing.T) {
	spec, err := buildSpec("c", nil, PodmanConfig{Image: "alpine", Cpus: 0.5})
	require.NoError(t, err)
	assert.Equal(t, int64(50000), *spec.ResourceLimits.CPU.Quota)
	assert.Equal(t, uint64(100000), *spec.ResourceLimits.CPU.Period)
	assert.Nil(t, spec.ResourceLimits.CPU.Shares)
	assert.Nil(t, spec.ResourceLimits.Memory)
}

func TestBuildSpecNetworkMode(t *testing.T) {
	ports := []PortMapping{{Target: 80, Published: 80}}

	for _, mode := range []string{"host", "none"} {
		spec, err := buildSpec("web-1", nil, PodmanConfig{Image: "alpine", NetworkMode: mode, Ports: ports})
		require.NoError(t, err)
		assert.Equal(t, mode, spec.NetNS.NSMode)
		assert.Nil(t, spec.Networks)
		assert.Nil(t, spec.PortMappings)
		assert.Nil(t, spec.ResourceLimits)
	}

	// Podman default network
	spec, err := buildSpec("web-1", nil, PodmanConfig{Image: "alpine", Ports: ports})
	require.NoError(t, err)
	assert.Nil(t, spec.NetNS)
	assert.Nil(t, spec.Networks)
	assert.Equal(t, []specPortMapping{{HostPort: 80, ContainerPort: 80, Protocol: "tcp"}}, spec.PortMappings)
}

func TestBuildSpecUser(t *testing.T) {
	spec, err := buildSpec("c", nil, PodmanConfig{Image: "alpine", User: "1000:1001"})
	require.NoError(t, err)
	assert.Equal(t, "1000:1001", spec.User)

	spec, err = buildSpec("c", nil, PodmanConfig{Image: "alpine"})
	require.NoError(t, err)
	assert.Empty(t, spec.User)
}

func TestNormalizeUser(t *testing.T) {
	for user, valid := range map[string]bool{
		"":          true,
		"0":         true,
		"1000":      true,
		"1000:1000": true,
		"nobody":    false,
		"1000:":     false,
		":1000":     false,
		"1000:1:1":  false,
		"-1":        false,
	} {
		c := PodmanConfig{Image: "alpine", User: user}
		_, err := c.normalize()
		if valid {
			assert.NoError(t, err, user)
		} else {
			assert.Error(t, err, user)
		}
	}
}

func TestBuildSpecEntrypoint(t *testing.T) {
	tests := []struct {
		name       string
		entrypoint ShellCommand
		command    ShellCommand
		wantEntry  []string
		wantCmd    []string
	}{
		{name: "image defaults"},
		{name: "entrypoint only", entrypoint: ShellCommand{"/bin/server"}, wantEntry: []string{"/bin/server"}},
		{name: "entrypoint and command", entrypoint: ShellCommand{"/bin/sh", "-c"}, command: ShellCommand{"echo hi"}, wantEntry: []string{"/bin/sh", "-c"}, wantCmd: []string{"echo hi"}},
		{name: "command keeps image entrypoint", command: ShellCommand{"sleep", "10"}, wantCmd: []string{"sleep", "10"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec, err := buildSpec("c", nil, PodmanConfig{Image: "alpine", Entrypoint: tt.entrypoint, Command: tt.command})
			require.NoError(t, err)
			assert.Equal(t, tt.wantEntry, spec.Entrypoint)
			assert.Equal(t, tt.wantCmd, spec.Command)
		})
	}
}

func TestBuildPullRequest(t *testing.T) {
	query, headers, err := buildPullRequest("nginx", nil)
	require.NoError(t, err)
	assert.Equal(t, "nginx", query.Get("reference"))
	assert.Empty(t, query.Get("tlsVerify"))
	assert.Nil(t, headers)

	query, headers, err = buildPullRequest("ghcr.io/org/app", &common.RegistryConfig{
		Host:          "ghcr.io",
		Auth:          common.RegistryAuth{Token: "secret"},
		SkipTLSVerify: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "false", query.Get("tlsVerify"))

	data, err := base64.URLEncoding.DecodeString(headers["X-Registry-Auth"])
	require.NoError(t, err)
	var auth map[string]string
	require.NoError(t, json.Unmarshal(data, &auth))
	assert.Equal(t, map[string]string{"username": "x-access-token", "password": "secret", "serveraddress": "ghcr.io"}, auth)

	_, headers, err = buildPullRequest("registry.local/app", &common.RegistryConfig{Host: "registry.local", Insecure: true})
	require.NoError(t, err)
	assert.Nil(t, headers)
}

func frame(stream logStream, payload string) []byte {
	header := make([]byte, 8)
	header[0] = byte(stream)
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
	return append(header, payload...)
}

func TestDemuxLogs(t *testing.T) {
	var input []byte
	input = append(input, frame(logStdout, "out1\n")...)
	input = append(input, frame(logStderr, "err1\n")...)
	input = append(input, frame(logStdout, "out2\n")...)

	var stdout, stderr bytes.Buffer
	require.NoError(t, demuxLogs(bytes.NewReader(input), logStdout, &stdout))
	require.NoError(t, demuxLogs(bytes.NewReader(input), logStderr, &stderr))
	assert.Equal(t, "out1\nout2\n", stdout.String())
	assert.Equal(t, "err1\n", stderr.String())

	assert.Error(t, demuxLogs(bytes.NewReader(input[:len(input)-2]), logStdout, &stdout))
}

func TestMapContainerStatus(t *testing.T) {
	for status, want := range map[string]common.DeploymentStatusCode{
		"created": common.DeploymentStatusReady,
		"running": common.DeploymentStatusRunning,
		"paused":  common.DeploymentStatusRunning,
		"exited":  common.DeploymentStatusStopped,
		"stopped": common.DeploymentStatusStopped,
	} {
		s, known := mapContainerStatus(status)
		assert.True(t, known, status)
		assert.Equal(t, want, s.StatusCode, status)
	}

	_, known := mapContainerStatus("stopping")
	assert.False(t, known)
}

func TestLifecycle(t *testing.T) {
	if os.Getenv(testSockEnv) == "" {
		t.Skipf("%s not set", testSockEnv)
	}

	driver, err := NewPodmanDriver(map[string]any{
		"image":       "docker.io/library/alpine",
		"environment": map[string]any{"GREETING": "hello"},
		"command":     []string{"sh", "-c", "echo $GREETING; echo oops >&2; sleep 300"},
		"volumes":     []any{"/data"},
		"networks":    []any{"realm-podman-test"},
		"socket":      os.Getenv(testSockEnv),
	})
	require.NoError(t, err)
	p := driver.(*PodmanDriver)

	client := newClient(p.config.Socket)
	defer client.close()
	require.NoError(t, client.ensureImage(p.config.Image))

	repo := db.GetDB().DeploymentsRepository
	did, err := repo.Create("podman-test", p, common.DeploymentStatus{StatusCode: common.DeploymentStatusReady}, PodmanEntryMetadata{})
	require.NoError(t, err)

	get := func() common.Deployment {
		d, err := repo.GetDeployment(did)
		require.NoError(t, err)
		return *d
	}

	require.NoError(t, p.Start(repo, get()))
	d := get()
	require.Equal(t, common.DeploymentStatusRunning, d.Status.StatusCode, d.Status.Reason)

	metadata, err := getPodmanMetadata(d)
	require.NoError(t, err)
	firstContainer := metadata.ContainerName
	assert.NotEmpty(t, firstContainer)
	assert.NotNil(t, metadata.IPAddress)
	assert.NotNil(t, metadata.GWAddress)

	s, err := p.UpdateStatus(repo, d)
	require.NoError(t, err)
	assert.Equal(t, common.DeploymentStatusRunning, s.StatusCode)

	var stdout, stderr []byte
	require.Eventually(t, func() bool {
		stdout, _, _ = p.ReadStdout(repo, d, 0)
		stderr, _, _ = p.ReadStderr(repo, d, 0)
		return len(stdout) > 0 && len(stderr) > 0
	}, 10*time.Second, 100*time.Millisecond)
	assert.Equal(t, "hello\n", string(stdout))
	assert.Equal(t, "oops\n", string(stderr))

	data, end, err := p.ReadStdout(repo, d, 2)
	require.NoError(t, err)
	assert.Equal(t, "llo\n", string(data))
	assert.Equal(t, int64(6), end)

	require.NoError(t, p.Kill(repo, get()))
	assert.Equal(t, common.DeploymentStatusStopped, get().Status.StatusCode)
	s, err = p.UpdateStatus(repo, get())
	require.NoError(t, err)
	assert.Equal(t, common.DeploymentStatusStopped, s.StatusCode)

	// Logs survive the stop
	stdout, _, err = p.ReadStdout(repo, get(), 0)
	require.NoError(t, err)
	assert.Equal(t, "hello\n", string(stdout))

	// Killing again a stopped container is a no-op
	require.NoError(t, p.Kill(repo, get()))

	// Restart replaces the previous container
	require.NoError(t, p.Start(repo, get()))
	metadata, err = getPodmanMetadata(get())
	require.NoError(t, err)
	assert.NotEqual(t, firstContainer, metadata.ContainerName)
	found, err := client.exists(containerPath(firstContainer) + "/exists")
	require.NoError(t, err)
	assert.False(t, found)

	require.NoError(t, p.Stop(repo, get()))
	assert.Equal(t, common.DeploymentStatusStopped, get().Status.StatusCode)

	require.NoError(t, p.Deprovision(repo, get()))
	found, err = client.exists(containerPath(metadata.ContainerName) + "/exists")
	require.NoError(t, err)
	assert.False(t, found)
	_, err = repo.GetDeployment(did)
	assert.Error(t, err)
}
