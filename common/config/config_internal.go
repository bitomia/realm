package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/go-viper/mapstructure/v2"
	"go.yaml.in/yaml/v3"

	"github.com/bitomia/realm/common"
)

func defaultSettings() map[string]any {
	// Set platform-specific default paths
	var dataPath, containerdSock, cniPath string
	if runtime.GOOS == "windows" {
		// Windows default paths
		programData := os.Getenv("ProgramData")
		if programData == "" {
			programData = "C:\\ProgramData"
		}
		programFiles := os.Getenv("ProgramFiles")
		if programFiles == "" {
			programFiles = "C:\\Program Files"
		}
		dataPath = filepath.Join(programData, "realm")
		containerdSock = "npipe:////./pipe/containerd-containerd"
		cniPath = filepath.Join(programFiles, "containerd", "cni", "bin")
	} else {
		// Linux/Unix default paths
		dataPath = "/var/lib/realm"
		containerdSock = "/run/containerd/containerd.sock"
		cniPath = "/usr/lib/cni"
	}

	return map[string]any{
		"data_path": dataPath,
		"log_level": "info",
		"agent": map[string]any{
			"cni_path":             cniPath,
			"volumes_pool":         "realm_volumes",
			"listen_address":       "0.0.0.0",
			"listen_port":          "9000",
			"disable_tcp":          false,
			"listen_socket_group":  DefaultSocketGroup,
			"log_format":           "text",
			"containerd_sock":      containerdSock,
			"containerd_namespace": "realm",
			"artifacts": map[string]any{
				"auth_required": false,
			},
		},
	}
}

// mergeSettings deep merges src over dst
func mergeSettings(dst, src map[string]any) {
	for key, value := range src {
		if value == nil {
			continue
		}
		if srcMap, ok := value.(map[string]any); ok {
			if dstMap, ok := dst[key].(map[string]any); ok {
				mergeSettings(dstMap, srcMap)
				continue
			}
		}
		dst[key] = value
	}
}

// applyEnvOverrides replaces every existing leaf setting with the REALM_<KEY>
// environment variable when set, e.g. agent.listen_port <- REALM_AGENT_LISTEN_PORT
func applyEnvOverrides(settings map[string]any, prefix string) {
	for key, value := range settings {
		path := prefix + key
		if m, ok := value.(map[string]any); ok && len(m) > 0 {
			applyEnvOverrides(m, path+"_")
			continue
		}
		if env := os.Getenv("REALM_" + strings.ToUpper(path)); env != "" {
			settings[key] = env
		}
	}
}

// findConfigFile resolves the config file path: flag, then REALM_CONFIG_FILE, then config.{yaml,yml,json} in the cwd.
func findConfigFile(configFilePath string) string {
	if configFilePath != "" {
		if _, err := os.Stat(configFilePath); err == nil {
			return configFilePath
		}
		return ""
	}

	if configFile := os.Getenv("REALM_CONFIG_FILE"); configFile != "" {
		if _, err := os.Stat(configFile); err == nil {
			return configFile
		}
		return ""
	}

	if cwd, err := os.Getwd(); err == nil {
		for _, ext := range []string{"yaml", "yml", "json"} {
			path := filepath.Join(cwd, "config."+ext)
			if _, err := os.Stat(path); err == nil {
				return path
			}
		}
	}

	return ""
}

func unmarshalConfigHandler(in io.Reader) (*Config, error) {
	var config Config
	file := map[string]any{}
	if in != nil {
		if err := yaml.NewDecoder(in).Decode(&file); err != nil && !errors.Is(err, io.EOF) {
			return &config, err
		}
	}

	settings := defaultSettings()
	mergeSettings(settings, file)
	applyEnvOverrides(settings, "")

	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result:           &config,
		TagName:          "json",
		WeaklyTypedInput: true,
		ErrorUnused:      true,
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			mapstructure.TextUnmarshallerHookFunc(),
			mapstructure.StringToTimeDurationHookFunc(),
			stringToTrimmedSliceHookFunc(","),
		),
	})
	if err != nil {
		return &config, err
	}
	if err := decoder.Decode(settings); err != nil {
		return &config, err
	}

	_, dataPathEnv := os.LookupEnv("REALM_DATA_PATH")
	config.dataPathSet = file["data_path"] != nil || dataPathEnv

	return &config, nil
}

func stringToTrimmedSliceHookFunc(sep string) mapstructure.DecodeHookFunc {
	return func(f reflect.Type, t reflect.Type, data any) (any, error) {
		if f.Kind() != reflect.String || t.Kind() != reflect.Slice {
			return data, nil
		}

		items := []string{}
		for item := range strings.SplitSeq(data.(string), sep) {
			if item = strings.TrimSpace(item); item != "" {
				items = append(items, item)
			}
		}
		return items, nil
	}
}

func readInConfig(configFilePath string) (*Config, error) {
	cfgPath := findConfigFile(configFilePath)
	if cfgPath == "" {
		slog.Warn("Config file not found: using default configuration.")
		return readConfig(unmarshalConfigHandler, nil, configFilePath)
	}

	absPath, err := filepath.Abs(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve path %s: %w", cfgPath, err)
	}
	f, err := os.Open(absPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open file %s: %w", absPath, err)
	}
	defer f.Close()

	// Resolve inclusions and expand env variables
	data, err := resolveConfig(f, filepath.Dir(absPath))
	if err != nil {
		return nil, err
	}

	return readConfig(unmarshalConfigHandler, bytes.NewBuffer(data), configFilePath)
}

func readConfigFromReader(in io.Reader) (*Config, error) {
	ex, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exPath := filepath.Dir(ex)

	// Resolve inclusions and expand env variables
	data, err := resolveConfig(in, exPath)
	if err != nil {
		return nil, err
	}

	return readConfig(unmarshalConfigHandler, bytes.NewBuffer(data), "")
}

func getUniqueValues[T any](nodes map[string]bool, values map[string]T) {
	for nodeName := range values {
		if _, exists := nodes[nodeName]; exists {
			log.Fatalf("duplicated node name: %s", nodeName)
		}
		nodes[nodeName] = true
	}
}

func detectCycle(load *common.Load, visited map[*common.Load]bool, recStack map[*common.Load]bool, path []string) error {
	visited[load] = true
	recStack[load] = true
	path = append(path, load.Name)

	for _, dep := range load.DependsOn {
		if !visited[dep] {
			if err := detectCycle(dep, visited, recStack, path); err != nil {
				return err
			}
		} else if recStack[dep] {
			// Found a cycle
			cycleStart := -1
			for i, name := range path {
				if name == dep.Name {
					cycleStart = i
					break
				}
			}
			cyclePath := append(path[cycleStart:], dep.Name)
			return fmt.Errorf("cycle detected in dependencies: %s", strings.Join(cyclePath, " -> "))
		}
	}

	recStack[load] = false
	return nil
}

func checkForCycles(l map[string]*common.Load) error {
	visited := make(map[*common.Load]bool)
	recStack := make(map[*common.Load]bool)

	for _, node := range l {
		if !visited[node] {
			if err := detectCycle(node, visited, recStack, []string{}); err != nil {
				return err
			}
		}
	}
	return nil
}

func readConfig(unmarshall func(in io.Reader) (*Config, error), in io.Reader, configFilePath string) (*Config, error) {
	config, err := unmarshall(in)
	if err != nil {
		return nil, err
	}

	if config.Agent.DisableTCP && config.Agent.ListenSocket == "" {
		return nil, fmt.Errorf("agent.disable_tcp requires agent.listen_socket to be set")
	}

	networkConfig := autodetectNetworkConfig()
	// If listen_address is configured with a specific IP (not 127.0.0.1 or 0.0.0.0), use it to find the network interface
	if config.Agent.ListenAddress != "127.0.0.1" && config.Agent.ListenAddress != "0.0.0.0" {
		configuredNetworkConfig, err := getNetworkConfigFromIP(config.Agent.ListenAddress)
		if err != nil {
			slog.Warn("Failed to get network config from configured listen_address, using auto-detected network", "listen_address", config.Agent.ListenAddress, "error", err)
		} else {
			networkConfig = configuredNetworkConfig
			slog.Info("Using network interface from configured listen_address", "ip", networkConfig.IPAddress.String(), "interface", networkConfig.Iface.Name)
		}
	}
	config.NetworkConfig = networkConfig

	// Populate node names from map keys
	for nodeName, node := range config.Nodes {
		node.Name = nodeName

		if len(node.Driver) == 0 {
			return nil, fmt.Errorf("driver required for node '%s'", nodeName)
		}

		driver, err := common.BuildNodeDriver(common.NewNodeContext(nodeName), common.NodeDriverConfig{Driver: node.Driver, DriverConfig: node.DriverConfig})
		if err != nil {
			return nil, fmt.Errorf("error building node driver '%s': %s", nodeName, err.Error())
		}
		if _, err := newNodeConfig(nodeName, node, driver); err != nil {
			return nil, err
		}
	}

	// Check load uniqueness
	l := make(map[string]bool)
	getUniqueValues(l, config.Loads)

	// Populate jobs
	for jobName, jobConfig := range config.Jobs {
		if jobConfig.Node == "" {
			return nil, fmt.Errorf("job '%s' with empty node field", jobName)
		}

		if len(jobConfig.Driver) == 0 {
			return nil, fmt.Errorf("driver required for job '%s'", jobName)
		}

		node, exists := nodesConfig[jobConfig.Node]
		if !exists {
			return nil, fmt.Errorf("node '%s' referenced by job '%s' does not exist", jobConfig.Node, jobName)
		}

		driver, err := common.BuildJobDriver(common.JobDriverConfig{Driver: jobConfig.Driver, DriverConfig: jobConfig.DriverConfig})
		if err != nil {
			return nil, fmt.Errorf("error building node driver '%s': %s", jobName, err.Error())
		}

		job, err := newJobConfig(jobName, node, driver)
		if err != nil {
			return nil, err
		}
		job.Description = jobConfig.Description
		job.Tags = jobConfig.Tags
	}

	// Populate loads
	allLoadDeps := make(map[string]common.LoadConfig)

	for loadName, loadConfig := range config.Loads {
		if loadConfig.Node == "" {
			return nil, fmt.Errorf("load '%s' with empty node field", loadName)
		}

		env := map[string]any{
			"nodes": slices.Collect(maps.Values(config.Nodes)),
			"selectAny": func(slice []any) any {
				if len(slice) == 0 {
					return nil
				}
				return slice[rand.Intn(len(slice))]
			},
		}
		program, err := expr.Compile(loadConfig.Node, expr.Env(env))
		if err == nil {
			output, err := expr.Run(program, env)
			if err != nil {
				fmt.Printf("%s\n", err)
				panic(err)
			}

			if node, ok := output.(*common.NodeConfig); ok {
				loadConfig.Node = node.Name
			} else {
				return nil, fmt.Errorf("node '%s' evaluated as expression doesn't return a node", loadConfig.Node)
			}
		} else if !strings.Contains(err.Error(), "unknown name") {
			panic(err)
		}

		node, exists := nodesConfig[loadConfig.Node]
		if !exists {
			return nil, fmt.Errorf("node '%s' referenced by load '%s' does not exist", loadConfig.Node, loadName)
		}
		if len(loadConfig.Driver) == 0 {
			return nil, fmt.Errorf("driver required for load '%s'", loadName)
		}
		driver, err := common.BuildLoadDriver(common.LoadDriverConfig{Driver: loadConfig.Driver, DriverConfig: loadConfig.DriverConfig})
		if err != nil {
			return nil, err
		}

		load, err := newLoadConfig(loadName, node, driver)
		if err != nil {
			return nil, err
		}
		load.Description = loadConfig.Description
		load.Tags = loadConfig.Tags
		allLoadDeps[loadName] = loadConfig
	}

	// Traverse all loads and build a DAG
	for loadName, load := range loadsConfig {
		// Dependencies listed in depends_on may name loads or jobs
		for _, dep := range allLoadDeps[loadName].DependsOn {
			_, isLoad := loadsConfig[dep]
			_, isJob := jobsConfig[dep]
			switch {
			case isLoad && isJob:
				return nil, fmt.Errorf("dependency '%s' of load '%s' is ambiguous: name used by load and a job", dep, loadName)
			case isJob:
				load.DependsOnJobs = append(load.DependsOnJobs, &common.Job{Name: dep})
			default:
				load.DependsOn = append(load.DependsOn, &common.Load{Name: dep})
			}
		}
		for _, dep := range allLoadDeps[loadName].DependsOnJobs {
			load.DependsOnJobs = append(load.DependsOnJobs, &common.Job{Name: dep})
		}
		if err := load.ResolveReferences(nodesConfig, loadsConfig, jobsConfig); err != nil {
			return nil, err
		}
	}

	// Check for cycles in the dependency graph
	if err := checkForCycles(loadsConfig); err != nil {
		return nil, err
	}

	// Build the loads graph
	if err := newLoadsConfigGraph(); err != nil {
		return nil, err
	}

	// Create chain loads
	for _, load := range loadsConfig {
		if err := load.UpdateLoadChains(loadsConfigGraph, loadsConfig); err != nil {
			return nil, err
		}
	}

	// Nodes hold their loads, sorted by name to keep their config deterministic
	for _, loadName := range slices.Sorted(maps.Keys(loadsConfig)) {
		load := loadsConfig[loadName]
		load.Node.Loads = append(load.Node.Loads, load.GetConfig())
	}

	// Populate instance fields
	config.processedNodes = make(map[string]*common.Node, len(nodesConfig))
	maps.Copy(config.processedNodes, nodesConfig)

	config.processedJobs = make(map[string]*common.Job, len(jobsConfig))
	maps.Copy(config.processedJobs, jobsConfig)

	config.processedLoads = make(map[string]*common.Load, len(loadsConfig))
	maps.Copy(config.processedLoads, loadsConfig)

	config.loadsGraph = loadsConfigGraph

	return config, nil
}
