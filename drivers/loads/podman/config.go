package podman

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/go-viper/mapstructure/v2"
)

// PodmanConfig follows the layout of a compose service.
//
// Fields accepting several syntaxes in compose (short and long volume and port
// syntax, environment as list or map, commands as string or list) are decoded
// into a single canonical form, which is the one reported back by Config().
type PodmanConfig struct {
	// Podman API socket, as a path or a unix:// URL.
	// Default: /run/podman/podman.sock
	Socket     string       `json:"socket,omitempty"`
	Image      string       `json:"image"`
	Entrypoint ShellCommand `json:"entrypoint,omitempty"`
	Command    ShellCommand `json:"command,omitempty"`
	WorkingDir string       `json:"working_dir,omitempty"`
	// "uid" or "uid:gid", numeric. Empty keeps the image USER.
	User        string        `json:"user,omitempty"`
	Environment Environment   `json:"environment,omitempty"`
	Volumes     []VolumeMount `json:"volumes,omitempty"`
	// "bridge" (default when networks are set), "host" or "none".
	// Empty uses the podman default network
	NetworkMode string        `json:"network_mode,omitempty"`
	Networks    Networks      `json:"networks,omitempty"`
	Ports       []PortMapping `json:"ports,omitempty"`
	MemLimit    ByteSize      `json:"mem_limit,omitempty"`
	Cpus        float64       `json:"cpus,omitempty"`
	CpuShares   uint64        `json:"cpu_shares,omitempty"`
	CpuQuota    int64         `json:"cpu_quota,omitempty"`
	CpuPeriod   uint64        `json:"cpu_period,omitempty"`
	Privileged  bool          `json:"privileged,omitempty"`
    CapAdd      []string      `json:"cap_add,omitempty"`
    SecurityOpt []string      `json:"security_opt,omitempty"`
}

// ShellCommand accepts a list or a string, split with shell quoting rules
type ShellCommand []string

// Environment accepts a list of KEY=VALUE or a map. Stored as a sorted list
type Environment []string

// Networks accepts a list of names or a map keyed by name
type Networks []string

// ByteSize accepts a number of bytes or a string with unit (b, k, m, g)
type ByteSize uint64

// Port accepts a number or a numeric string
type Port uint16

const (
	VolumeTypeBind   = "bind"
	VolumeTypeVolume = "volume"
)

// VolumeMount is the compose long volume syntax. The short syntax
// "[SOURCE:]TARGET[:ro|rw]" is accepted too: a SOURCE starting with '/', '.'
// or '~' is a bind mount, otherwise it is a named volume. Without SOURCE the
// volume is anonymous.
type VolumeMount struct {
	Type     string `json:"type"`
	Source   string `json:"source,omitempty"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// PortMapping is the compose long port syntax. The short syntax
// "[HOST_IP:][PUBLISHED:]TARGET[/PROTOCOL]" is accepted too.
// Without published port podman picks a free one.
type PortMapping struct {
	Target    Port   `json:"target"`
	Published Port   `json:"published,omitempty"`
	HostIP    string `json:"host_ip,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
}

const defaultCpuPeriod = 100000

var userPattern = regexp.MustCompile(`^[0-9]+(:[0-9]+)?$`)

func decodeConfig(input any) (PodmanConfig, error) {
	var config PodmanConfig
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		// Configure mapstructure decoder to use 'json' tags
		// because it has to work for config files (yaml)
		// and for remote commands (json)
		TagName:     "json",
		ErrorUnused: true,
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			decodeShellCommand,
			decodeEnvironment,
			decodeNetworks,
			decodeByteSize,
			decodePort,
			decodeVolumeMount,
			decodePortMapping,
			decodeFloat,
		),
		Result: &config,
	})
	if err != nil {
		return config, err
	}
	if err := decoder.Decode(input); err != nil {
		return config, err
	}
	return config, nil
}

func decodeShellCommand(from reflect.Type, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[ShellCommand]() || from.Kind() != reflect.String {
		return data, nil
	}
	return splitShell(data.(string))
}

func decodeEnvironment(from reflect.Type, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[Environment]() || from.Kind() != reflect.Map {
		return data, nil
	}
	env := Environment{}
	for key, value := range toStringMap(data) {
		if value == nil {
			env = append(env, key)
		} else {
			env = append(env, fmt.Sprintf("%s=%v", key, value))
		}
	}
	sort.Strings(env)
	return env, nil
}

func decodeNetworks(from reflect.Type, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[Networks]() || from.Kind() != reflect.Map {
		return data, nil
	}
	networks := Networks{}
	for name, options := range toStringMap(data) {
		if value := reflect.ValueOf(options); options != nil && (value.Kind() != reflect.Map || value.Len() > 0) {
			return nil, fmt.Errorf("networks: options for network '%s' are not supported", name)
		}
		networks = append(networks, name)
	}
	sort.Strings(networks)
	return networks, nil
}

func decodeByteSize(from reflect.Type, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[ByteSize]() || from.Kind() != reflect.String {
		return data, nil
	}
	return parseByteSize(data.(string))
}

func decodePort(from reflect.Type, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[Port]() || from.Kind() != reflect.String {
		return data, nil
	}
	return parsePort(data.(string))
}

func decodeFloat(from reflect.Type, to reflect.Type, data any) (any, error) {
	if to.Kind() != reflect.Float64 || from.Kind() != reflect.String {
		return data, nil
	}
	return strconv.ParseFloat(data.(string), 64)
}

func decodeVolumeMount(from reflect.Type, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[VolumeMount]() || from.Kind() != reflect.String {
		return data, nil
	}
	return parseVolume(data.(string))
}

func decodePortMapping(from reflect.Type, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[PortMapping]() {
		return data, nil
	}
	switch from.Kind() {
	case reflect.String:
		return parsePortMapping(data.(string))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return parsePortMapping(fmt.Sprint(data))
	}
	return data, nil
}

// toStringMap accepts the map types produced by yaml and json decoders
func toStringMap(data any) map[string]any {
	result := map[string]any{}
	value := reflect.ValueOf(data)
	for _, key := range value.MapKeys() {
		result[fmt.Sprint(key.Interface())] = value.MapIndex(key).Interface()
	}
	return result
}

// splitShell splits a command line honoring single quotes, double quotes and
// backslash escapes, as compose does for string commands
func splitShell(line string) (ShellCommand, error) {
	args := ShellCommand{}
	var current strings.Builder
	inArg := false
	var quote rune

	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case quote == '"':
			if r == '"' {
				quote = 0
			} else if r == '\\' && i+1 < len(runes) && strings.ContainsRune(`"\$`+"`", runes[i+1]) {
				i++
				current.WriteRune(runes[i])
			} else {
				current.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inArg = true
		case r == '\\':
			if i+1 < len(runes) {
				i++
				current.WriteRune(runes[i])
			}
			inArg = true
		case r == ' ' || r == '\t' || r == '\n':
			if inArg {
				args = append(args, current.String())
				current.Reset()
				inArg = false
			}
		default:
			current.WriteRune(r)
			inArg = true
		}
	}

	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote in command: %s", line)
	}
	if inArg {
		args = append(args, current.String())
	}
	return args, nil
}

func parseByteSize(s string) (ByteSize, error) {
	value := strings.ToLower(strings.TrimSpace(s))
	value = strings.TrimSuffix(value, "b")

	multiplier := uint64(1)
	if n := len(value); n > 0 {
		switch value[n-1] {
		case 'k':
			multiplier = 1 << 10
		case 'm':
			multiplier = 1 << 20
		case 'g':
			multiplier = 1 << 30
		}
		if multiplier != 1 {
			value = value[:n-1]
		}
	}

	number, err := strconv.ParseFloat(value, 64)
	if err != nil || number < 0 {
		return 0, fmt.Errorf("invalid byte size '%s'", s)
	}
	return ByteSize(number * float64(multiplier)), nil
}

func parsePort(s string) (Port, error) {
	port, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		if strings.Contains(s, "-") {
			return 0, fmt.Errorf("port ranges are not supported: '%s'", s)
		}
		return 0, fmt.Errorf("invalid port '%s'", s)
	}
	return Port(port), nil
}

func parseVolume(s string) (VolumeMount, error) {
	parts := strings.Split(s, ":")

	switch len(parts) {
	case 1:
		return VolumeMount{Type: VolumeTypeVolume, Target: parts[0]}, nil
	case 2, 3:
		volume := VolumeMount{Type: volumeType(parts[0]), Source: parts[0], Target: parts[1]}
		if len(parts) == 3 {
			switch parts[2] {
			case "ro":
				volume.ReadOnly = true
			case "rw":
			default:
				return VolumeMount{}, fmt.Errorf("volume '%s': unsupported mode '%s'", s, parts[2])
			}
		}
		return volume, nil
	default:
		return VolumeMount{}, fmt.Errorf("invalid volume '%s'", s)
	}
}

func volumeType(source string) string {
	if source == "" || strings.HasPrefix(source, "/") || strings.HasPrefix(source, ".") || strings.HasPrefix(source, "~") {
		return VolumeTypeBind
	}
	return VolumeTypeVolume
}

func parsePortMapping(s string) (PortMapping, error) {
	var mapping PortMapping

	spec, protocol, found := strings.Cut(s, "/")
	if found {
		mapping.Protocol = protocol
	}

	// The host IP may be an IPv6 address in brackets
	if strings.HasPrefix(spec, "[") {
		end := strings.Index(spec, "]:")
		if end < 0 {
			return mapping, fmt.Errorf("invalid port '%s'", s)
		}
		mapping.HostIP = spec[1:end]
		spec = spec[end+2:]
	}

	parts := strings.Split(spec, ":")
	if len(parts) == 3 && mapping.HostIP == "" {
		mapping.HostIP = parts[0]
		parts = parts[1:]
	}

	var err error
	switch len(parts) {
	case 1:
		mapping.Target, err = parsePort(parts[0])
	case 2:
		if parts[0] != "" {
			if mapping.Published, err = parsePort(parts[0]); err != nil {
				return mapping, err
			}
		}
		mapping.Target, err = parsePort(parts[1])
	default:
		return mapping, fmt.Errorf("invalid port '%s'", s)
	}
	return mapping, err
}

// normalize validates the configuration and fills in defaults
func (c *PodmanConfig) normalize() ([]string, error) {
	var warnings []string

	if c.Image == "" {
		return nil, fmt.Errorf("container image not specified")
	}

	c.Socket = strings.TrimPrefix(c.Socket, "unix://")
	if c.Socket == "" {
		c.Socket = DefaultSocket
	}

	if c.User != "" && !userPattern.MatchString(c.User) {
		return nil, fmt.Errorf("invalid user '%s': must be 'uid' or 'uid:gid' with numeric ids", c.User)
	}

	if c.NetworkMode == "" && len(c.Networks) > 0 {
		c.NetworkMode = "bridge"
	}
	switch c.NetworkMode {
	case "", "bridge":
	case "host", "none":
		if len(c.Networks) > 0 {
			return nil, fmt.Errorf("network_mode '%s' cannot be combined with networks", c.NetworkMode)
		}
		if len(c.Ports) > 0 {
			warnings = append(warnings, fmt.Sprintf("ports will be ignored in network_mode '%s'", c.NetworkMode))
		}
	default:
		return nil, fmt.Errorf("invalid network_mode '%s': must be 'bridge', 'host' or 'none'", c.NetworkMode)
	}

	for i := range c.Volumes {
		volume := &c.Volumes[i]
		if volume.Type == "" {
			if volume.Source == "" {
				volume.Type = VolumeTypeVolume
			} else {
				volume.Type = volumeType(volume.Source)
			}
		}
		if volume.Target == "" || !filepath.IsAbs(volume.Target) {
			return nil, fmt.Errorf("volumes: target must be an absolute path, got '%s'", volume.Target)
		}
		switch volume.Type {
		case VolumeTypeBind:
			if volume.Source == "" {
				return nil, fmt.Errorf("volumes: bind mount for '%s' requires a source", volume.Target)
			}
			if volume.Source == "~" || strings.HasPrefix(volume.Source, "~/") {
				home, err := os.UserHomeDir()
				if err != nil {
					return nil, fmt.Errorf("volumes: cannot expand '%s': %w", volume.Source, err)
				}
				volume.Source = filepath.Join(home, strings.TrimPrefix(volume.Source, "~"))
			}
		case VolumeTypeVolume:
		default:
			return nil, fmt.Errorf("volumes: invalid type '%s': must be 'bind' or 'volume'", volume.Type)
		}
	}

	for i := range c.Ports {
		port := &c.Ports[i]
		if port.Target == 0 {
			return nil, fmt.Errorf("ports: target port is required")
		}
		if port.Protocol == "" {
			port.Protocol = "tcp"
		}
		if port.Protocol != "tcp" && port.Protocol != "udp" && port.Protocol != "sctp" {
			return nil, fmt.Errorf("ports: invalid protocol '%s'", port.Protocol)
		}
	}

	if c.Cpus < 0 {
		return nil, fmt.Errorf("cpus must be positive")
	}
	if c.Cpus > 0 && (c.CpuQuota != 0 || c.CpuPeriod != 0) {
		return nil, fmt.Errorf("cpus cannot be combined with cpu_quota or cpu_period")
	}
	if c.MemLimit > math.MaxInt64 {
		return nil, fmt.Errorf("mem_limit is too large")
	}

	return warnings, nil
}

// cpuLimits returns the CFS quota and period, translating cpus when given
func (c *PodmanConfig) cpuLimits() (quota int64, period uint64) {
	if c.Cpus > 0 {
		return int64(c.Cpus * defaultCpuPeriod), defaultCpuPeriod
	}
	return c.CpuQuota, c.CpuPeriod
}

// primaryNetwork is the network used to report the container addresses.
// Empty when attached to the podman default network
func (c *PodmanConfig) primaryNetwork() string {
	if len(c.Networks) > 0 {
		return c.Networks[0]
	}
	return ""
}
