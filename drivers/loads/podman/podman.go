package podman

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bitomia/realm/agent/cruntime"
	"github.com/bitomia/realm/agent/db"
	"github.com/bitomia/realm/common"
)

// Version prefix of the libpod REST API. Podman accepts older API versions
// on newer services, so v4 covers podman 4.x and 5.x
const apiPrefix = "http://d/v4.0.0/libpod"

// apiError is the error payload returned by the libpod API
type apiError struct {
	StatusCode int    `json:"response"`
	Cause      string `json:"cause"`
	Message    string `json:"message"`
}

func (e *apiError) Error() string {
	return fmt.Sprintf("podman api: %d: %s", e.StatusCode, e.Message)
}

func isNotFound(err error) bool {
	var aErr *apiError
	return errors.As(err, &aErr) && aErr.StatusCode == http.StatusNotFound
}

type client struct {
	http *http.Client
}

func newClient(sock string) *client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}
	return &client{http: &http.Client{Transport: transport}}
}

func (c *client) close() {
	c.http.CloseIdleConnections()
}

// do sends a request to the libpod API. Responses with status >= 400 are
// returned as *apiError
func (c *client) do(method string, path string, query url.Values, body any, headers map[string]string) (*http.Response, error) {
	u := apiPrefix + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, u, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("podman api: %s %s: %w", method, path, err)
	}

	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		aErr := &apiError{StatusCode: resp.StatusCode}
		data, _ := io.ReadAll(resp.Body)
		if err := json.Unmarshal(data, aErr); err != nil || aErr.Message == "" {
			aErr.Message = strings.TrimSpace(string(data))
		}
		aErr.StatusCode = resp.StatusCode
		return nil, aErr
	}

	return resp, nil
}

// call sends a request and decodes the JSON response into out, if not nil
func (c *client) call(method string, path string, query url.Values, body any, out any) error {
	resp, err := c.do(method, path, query, body, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if out == nil || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// exists queries one of the "exists" endpoints, which answer 204 or 404
func (c *client) exists(path string) (bool, error) {
	err := c.call(http.MethodGet, path, nil, nil, nil)
	if err == nil {
		return true, nil
	}
	if isNotFound(err) {
		return false, nil
	}
	return false, err
}

func getPodmanVersion(sock string) (string, error) {
	c := newClient(sock)
	defer c.close()

	var version struct {
		Version string `json:"Version"`
	}
	if err := c.call(http.MethodGet, "/version", nil, nil, &version); err != nil {
		return "", err
	}
	return version.Version, nil
}

func nodeRegistries() []common.RegistryConfig {
	database := db.GetDB()
	if database == nil {
		return nil
	}

	node, err := database.NodesRepository.GetSelf()
	if err != nil {
		slog.Warn("podman.nodeRegistries", "msg", "node config not available", "error", err)
		return nil
	}

	return node.Registries
}

// ensureImage pulls the image if it is not available locally
func (c *client) ensureImage(image string) error {
	found, err := c.exists("/images/" + image + "/exists")
	if err != nil {
		return err
	}
	if found {
		return nil
	}

	slog.Info("podman.ensureImage", "msg", "pulling image", "image", image)

	host := cruntime.GetRegistryHost(image)
	query, headers, err := buildPullRequest(image, common.FindRegistryConfig(nodeRegistries(), host))
	if err != nil {
		return err
	}

	resp, err := c.do(http.MethodPost, "/images/pull", query, nil, headers)
	if err != nil {
		return fmt.Errorf("failed to pull image %s: %w", image, err)
	}
	defer resp.Body.Close()

	// The pull report is streamed as JSON objects, errors are reported
	// in-band with a 200 status code
	decoder := json.NewDecoder(resp.Body)
	for {
		var report struct {
			Error string `json:"error"`
		}
		if err := decoder.Decode(&report); err != nil {
			if err == io.EOF {
				break
			}
			return fmt.Errorf("failed to pull image %s: %w", image, err)
		}
		if report.Error != "" {
			return fmt.Errorf("failed to pull image %s: %s", image, report.Error)
		}
	}

	slog.Info("podman.ensureImage", "msg", "image pulled", "image", image)
	return nil
}

func buildPullRequest(image string, regCfg *common.RegistryConfig) (url.Values, map[string]string, error) {
	query := url.Values{}
	query.Set("reference", image)
	query.Set("quiet", "true")

	if regCfg == nil {
		return query, nil, nil
	}

	if regCfg.Insecure || regCfg.SkipTLSVerify {
		query.Set("tlsVerify", "false")
	}

	if regCfg.CAFile != "" {
		slog.Warn("podman.ensureImage", "msg", "ca_file is not supported by the podman API, configure it in the podman service host instead", "registry", regCfg.Host, "path", fmt.Sprintf("/etc/containers/certs.d/%s/ca.crt", regCfg.Host))
	}

	username, password := registryCredentials(regCfg)
	if username == "" {
		return query, nil, nil
	}

	auth, err := json.Marshal(map[string]string{
		"username":      username,
		"password":      password,
		"serveraddress": regCfg.Host,
	})
	if err != nil {
		return nil, nil, err
	}

	return query, map[string]string{"X-Registry-Auth": base64.URLEncoding.EncodeToString(auth)}, nil
}

func registryCredentials(regCfg *common.RegistryConfig) (string, string) {
	// Token-based auth (e.g., GitHub PAT)
	// Use token as password with a placeholder username
	if regCfg.Auth.Token != "" {
		return "x-access-token", regCfg.Auth.Token
	}
	return regCfg.Auth.Username, regCfg.Auth.Password
}

// ensureNetwork creates the podman network if it does not exist yet.
// DNS is enabled, as compose does, so containers can resolve each other by name
func (c *client) ensureNetwork(network string) error {
	path := "/networks/" + url.PathEscape(network)
	found, err := c.exists(path + "/exists")
	if err != nil {
		return err
	}
	if found {
		return nil
	}

	slog.Info("podman.ensureNetwork", "msg", "creating network", "network", network)

	body := map[string]any{
		"name":        network,
		"driver":      "bridge",
		"dns_enabled": true,
	}
	if err := c.call(http.MethodPost, "/networks/create", nil, body, nil); err != nil {
		// Another deployment might have created it concurrently
		if found, _ := c.exists(path + "/exists"); found {
			return nil
		}
		return fmt.Errorf("failed to create network %s: %w", network, err)
	}
	return nil
}

// Subset of the libpod SpecGenerator used to create containers
type specGenerator struct {
	Name               string                `json:"name"`
	Image              string                `json:"image"`
	Labels             map[string]string     `json:"labels,omitempty"`
	Env                map[string]string     `json:"env,omitempty"`
	Entrypoint         []string              `json:"entrypoint,omitempty"`
	Command            []string              `json:"command,omitempty"`
	WorkDir            string                `json:"work_dir,omitempty"`
	User               string                `json:"user,omitempty"`
	Mounts             []specMount           `json:"mounts,omitempty"`
	Volumes            []specNamedVolume     `json:"volumes,omitempty"`
	NetNS              *specNamespace        `json:"netns,omitempty"`
	Networks           map[string]struct{}   `json:"Networks,omitempty"`
	PortMappings       []specPortMapping     `json:"portmappings,omitempty"`
	ResourceLimits     *specResourceLimits   `json:"resource_limits,omitempty"`
	LogConfiguration   *specLogConfiguration `json:"log_configuration,omitempty"`
	Privileged         bool                  `json:"privileged,omitempty"`
    CapAdd             []string              `json:"cap_add,omitempty"`
    SeccompProfilePath string                `json:"seccomp_profile_path,omitempty"`
    ApparmorProfile    string                `json:"apparmor_profile,omitempty"`
    SelinuxOpts        []string              `json:"selinux_opts,omitempty"`
    NoNewPrivileges    bool                  `json:"no_new_privileges,omitempty"`
    Unmask             []string              `json:"unmask,omitempty"`
}

type specMount struct {
	Type        string   `json:"type"`
	Source      string   `json:"source"`
	Destination string   `json:"destination"`
	Options     []string `json:"options,omitempty"`
}

type specNamedVolume struct {
	Name        string   `json:"Name,omitempty"`
	Dest        string   `json:"Dest"`
	Options     []string `json:"Options,omitempty"`
	IsAnonymous bool     `json:"IsAnonymous"`
}

type specNamespace struct {
	NSMode string `json:"nsmode"`
}

type specPortMapping struct {
	HostIP        string `json:"host_ip,omitempty"`
	HostPort      uint16 `json:"host_port"`
	ContainerPort uint16 `json:"container_port"`
	Protocol      string `json:"protocol,omitempty"`
}

type specResourceLimits struct {
	Memory *specMemory `json:"memory,omitempty"`
	CPU    *specCPU    `json:"cpu,omitempty"`
}

type specMemory struct {
	Limit *int64 `json:"limit,omitempty"`
}

type specCPU struct {
	Shares *uint64 `json:"shares,omitempty"`
	Quota  *int64  `json:"quota,omitempty"`
	Period *uint64 `json:"period,omitempty"`
}

type specLogConfiguration struct {
	Driver string `json:"driver"`
}

// buildSpec translates the driver configuration into a libpod SpecGenerator.
//
// Entrypoint and command follow the compose semantics: an entrypoint discards
// the image command, and a command alone keeps the image entrypoint.
func buildSpec(containerName string, labels map[string]string, c PodmanConfig) (*specGenerator, error) {
    var seccompProfilePath, apparmorProfile string
    var selinuxOpts, unmask []string
    var noNewPrivileges bool
    for _, opt := range c.SecurityOpt {
        re := regexp.MustCompile(`[:=]`)
        split := re.Split(opt, 2)

        if len(split) == 1 && split[0] != "no-new-privileges" {
            return nil, fmt.Errorf("security_opt: %s must have value", split[0])
        }

        switch split[0] {
            case "label":
                selinuxOpts = append(selinuxOpts, split[1])
            case "apparmor":
                apparmorProfile = split[1]
            case "seccomp":
                seccompProfilePath = split[1]
            case "systempaths":
                if split[1] != "unconfined" {
                    return nil, fmt.Errorf("security_opt: systempaths must have a valid value")
                }
                unmask = append(unmask, "ALL")
            case "no-new-privileges":
                if len(split) == 1 || split[1] == "true" {
                    noNewPrivileges = true
                } else if split[1] == "false" {
                    noNewPrivileges = false
                } else {
                    return nil, fmt.Errorf("security_opt: no-new-privileges must have a valid value")
                }
            default:
                return nil, fmt.Errorf("security_opt: %s is not a valid value", split[0])
        }
    }

	spec := &specGenerator{
		Name:               containerName,
		Image:              c.Image,
		Labels:             labels,
		Entrypoint:         c.Entrypoint,
		Command:            c.Command,
		WorkDir:            c.WorkingDir,
		User:               c.User,
		Privileged:         c.Privileged,
		CapAdd:             c.CapAdd,
		SeccompProfilePath: seccompProfilePath,
		ApparmorProfile:    apparmorProfile,
		SelinuxOpts:        selinuxOpts,
		NoNewPrivileges:    noNewPrivileges,
		Unmask:             unmask,
		// k8s-file keeps stdout and stderr apart and lives as long as the container
		LogConfiguration: &specLogConfiguration{Driver: "k8s-file"},
	}

	if len(c.Environment) > 0 {
		spec.Env = make(map[string]string, len(c.Environment))
		for _, env := range c.Environment {
			name, value, _ := strings.Cut(env, "=")
			spec.Env[name] = value
		}
	}

	limits := &specResourceLimits{}
	if c.MemLimit > 0 {
		memLimit := int64(c.MemLimit)
		limits.Memory = &specMemory{Limit: &memLimit}
	}
	if quota, period := c.cpuLimits(); c.CpuShares > 0 || quota != 0 || period > 0 {
		limits.CPU = &specCPU{}
		if c.CpuShares > 0 {
			limits.CPU.Shares = &c.CpuShares
		}
		if quota != 0 {
			limits.CPU.Quota = &quota
		}
		if period > 0 {
			limits.CPU.Period = &period
		}
	}
	if limits.Memory != nil || limits.CPU != nil {
		spec.ResourceLimits = limits
	}

	for _, volume := range c.Volumes {
		switch volume.Type {
		case VolumeTypeBind:
			source, err := filepath.Abs(volume.Source)
			if err != nil {
				return nil, fmt.Errorf("bind mount: invalid source %s: %w", volume.Source, err)
			}
			options := []string{"rbind", "rw"}
			if volume.ReadOnly {
				options = []string{"rbind", "ro"}
			}
			spec.Mounts = append(spec.Mounts, specMount{Type: "bind", Source: source, Destination: volume.Target, Options: options})
		case VolumeTypeVolume:
			named := specNamedVolume{Name: volume.Source, Dest: volume.Target, IsAnonymous: volume.Source == ""}
			if volume.ReadOnly {
				named.Options = []string{"ro"}
			}
			spec.Volumes = append(spec.Volumes, named)
		default:
			return nil, fmt.Errorf("volumes: invalid type '%s'", volume.Type)
		}
	}

	switch c.NetworkMode {
	case "host", "none":
		spec.NetNS = &specNamespace{NSMode: c.NetworkMode}
		return spec, nil
	case "bridge":
		spec.NetNS = &specNamespace{NSMode: "bridge"}
	}

	if len(c.Networks) > 0 {
		spec.Networks = make(map[string]struct{}, len(c.Networks))
		for _, network := range c.Networks {
			spec.Networks[network] = struct{}{}
		}
	}

	for _, port := range c.Ports {
		protocol := port.Protocol
		if protocol == "" {
			protocol = "tcp"
		}
		spec.PortMappings = append(spec.PortMappings, specPortMapping{
			HostIP:        port.HostIP,
			HostPort:      uint16(port.Published),
			ContainerPort: uint16(port.Target),
			Protocol:      protocol,
		})
	}

	return spec, nil
}

func (c *client) createContainer(spec *specGenerator) error {
	var created struct {
		Warnings []string `json:"Warnings"`
	}
	if err := c.call(http.MethodPost, "/containers/create", nil, spec, &created); err != nil {
		return fmt.Errorf("failed to create container %s: %w", spec.Name, err)
	}
	for _, warning := range created.Warnings {
		slog.Warn("podman.createContainer", "container", spec.Name, "warning", warning)
	}
	return nil
}

func containerPath(containerName string) string {
	return "/containers/" + url.PathEscape(containerName)
}

func (c *client) startContainer(containerName string) error {
	if err := c.call(http.MethodPost, containerPath(containerName)+"/start", nil, nil, nil); err != nil {
		return fmt.Errorf("failed to start container %s: %w", containerName, err)
	}
	return nil
}

// stopContainer stops the container with its stop signal, killing it after
// the container stop timeout. Already stopped containers are ignored
func (c *client) stopContainer(containerName string) error {
	if err := c.call(http.MethodPost, containerPath(containerName)+"/stop", nil, nil, nil); err != nil {
		return fmt.Errorf("failed to stop container %s: %w", containerName, err)
	}
	return nil
}

// killContainer sends SIGKILL to the container and waits until it exits.
// Already stopped containers are ignored
func (c *client) killContainer(containerName string) error {
	query := url.Values{}
	query.Set("signal", "SIGKILL")
	if err := c.call(http.MethodPost, containerPath(containerName)+"/kill", query, nil, nil); err != nil {
		var aErr *apiError
		if errors.As(err, &aErr) && aErr.StatusCode == http.StatusConflict {
			return nil
		}
		return fmt.Errorf("failed to kill container %s: %w", containerName, err)
	}

	query = url.Values{}
	query.Set("condition", "stopped")
	query.Add("condition", "exited")
	if err := c.call(http.MethodPost, containerPath(containerName)+"/wait", query, nil, nil); err != nil {
		return fmt.Errorf("failed to wait container %s: %w", containerName, err)
	}
	return nil
}

// removeContainer force removes the container and its anonymous volumes.
// Missing containers are ignored
func (c *client) removeContainer(containerName string) error {
	query := url.Values{}
	query.Set("force", "true")
	query.Set("volumes", "true")
	if err := c.call(http.MethodDelete, containerPath(containerName), query, nil, nil); err != nil && !isNotFound(err) {
		return fmt.Errorf("failed to remove container %s: %w", containerName, err)
	}
	return nil
}

type containerInspect struct {
	State struct {
		Status   string `json:"Status"`
		ExitCode int    `json:"ExitCode"`
	} `json:"State"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
			Gateway   string `json:"Gateway"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

func (c *client) inspectContainer(containerName string) (*containerInspect, error) {
	var inspect containerInspect
	if err := c.call(http.MethodGet, containerPath(containerName)+"/json", nil, nil, &inspect); err != nil {
		return nil, err
	}
	return &inspect, nil
}

func (c *client) containerAddresses(containerName string, network string) (ip *net.IP, gw *net.IP, err error) {
	inspect, err := c.inspectContainer(containerName)
	if err != nil {
		return nil, nil, err
	}

	// Without a network name, use the one podman attached the container to
	if network == "" {
		for name := range inspect.NetworkSettings.Networks {
			network = name
			break
		}
	}

	settings, ok := inspect.NetworkSettings.Networks[network]
	if !ok {
		return nil, nil, fmt.Errorf("container %s not attached to network %s", containerName, network)
	}

	if parsed := net.ParseIP(settings.IPAddress); parsed != nil {
		ip = &parsed
	}
	if parsed := net.ParseIP(settings.Gateway); parsed != nil {
		gw = &parsed
	}
	return ip, gw, nil
}

type logStream byte

const (
	logStdout logStream = 1
	logStderr logStream = 2
)

func (c *client) logs(containerName string, stream logStream, follow bool) (io.ReadCloser, error) {
	query := url.Values{}
	query.Set("stdout", fmt.Sprint(stream == logStdout))
	query.Set("stderr", fmt.Sprint(stream == logStderr))
	query.Set("follow", fmt.Sprint(follow))

	resp, err := c.do(http.MethodGet, containerPath(containerName)+"/logs", query, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to read logs of container %s: %w", containerName, err)
	}
	return resp.Body, nil
}

// demuxLogs copies the payload of the given stream from a multiplexed log
// response. Each frame has an 8 bytes header: stream type, 3 bytes of
// padding and the big endian payload size
func demuxLogs(r io.Reader, stream logStream, w io.Writer) error {
	reader := bufio.NewReader(r)
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(reader, header); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}

		size := int64(binary.BigEndian.Uint32(header[4:]))
		dst := io.Discard
		if logStream(header[0]) == stream {
			dst = w
		}
		if _, err := io.CopyN(dst, reader, size); err != nil {
			return err
		}
	}
}

// readLogs returns the container stdout or stderr starting at offset
func (c *client) readLogs(containerName string, stream logStream, offset int64) ([]byte, int64, error) {
	body, err := c.logs(containerName, stream, false)
	if err != nil {
		return nil, 0, err
	}
	defer body.Close()

	var buf bytes.Buffer
	if err := demuxLogs(body, stream, &buf); err != nil {
		return nil, 0, err
	}

	data := buf.Bytes()
	if offset < 0 || offset > int64(len(data)) {
		return []byte{}, int64(len(data)), nil
	}
	return data[offset:], int64(len(data)), nil
}

// streamLogs follows the container stdout or stderr until the container stops
// or the writer fails
func (c *client) streamLogs(containerName string, stream logStream, w io.Writer) error {
	body, err := c.logs(containerName, stream, true)
	if err != nil {
		return err
	}
	defer body.Close()

	return demuxLogs(body, stream, newFlushWriter(w))
}

type flushWriter struct {
	w       io.Writer
	flusher http.Flusher
}

func newFlushWriter(w io.Writer) io.Writer {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return w
	}
	return &flushWriter{w: w, flusher: flusher}
}

func (f *flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	f.flusher.Flush()
	return n, err
}
