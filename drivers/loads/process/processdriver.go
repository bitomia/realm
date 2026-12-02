package process

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/go-viper/mapstructure/v2"
	process "github.com/shirou/gopsutil/v4/process"

	configPkg "github.com/bitomia/realm/agent/config"
	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/internal"
	"github.com/bitomia/realm/internal/uuid"
)

const ProcessDriverID common.LoadDriverID = "process"

var processGroups sync.Map

type ProcessConfig struct {
	StartCmd       string  `json:"start_cmd"`
	StartArgs      *string `json:"start_args,omitempty"`
	WorkingDir     *string `json:"working_dir,omitempty"`
	StopSignal     *string `json:"stop_signal,omitempty"`
	UseProcessName *bool   `json:"use_process_name,omitempty"`
}

type ProcessDriver struct {
	StopSignal *int
	config     ProcessConfig
}

type ProcessEntryMetadata struct {
	Pid        int    `json:"pid,omitempty"`
	StdoutPath string `json:"stdout_path,omitempty"`
	StderrPath string `json:"stderr_path,omitempty"`
	CreateTime int64  `json:"create_time,omitempty"`
}

func NewProcessDriver(c any) (common.LoadDriver, error) {
	var config = ProcessConfig{}

	// Configure mapstructure decoder to use 'json' tags
	// because it has to work for config files (yaml)
	// and for remote commands (json)
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		TagName: "json",
		Result:  &config,
	})
	if err != nil {
		return nil, err
	}
	if err := decoder.Decode(c); err != nil {
		return nil, err
	}

	var stopSignal *int = nil
	if config.StopSignal != nil {
		if stopSignalAux, ok := internal.StringToSignal(*config.StopSignal); !ok {
			return nil, fmt.Errorf("invalid StopSignal")
		} else {
			stopSignal = &stopSignalAux
		}
	}

	driver := &ProcessDriver{
		StopSignal: stopSignal,
		config:     config,
	}

	if err := driver.verifyConfig(); err != nil {
		return nil, err
	}
	return driver, nil
}

func (c ProcessDriver) ID() common.LoadDriverID {
	return ProcessDriverID
}

func (c ProcessDriver) Info() common.LoadDriverInfo {
	return common.LoadDriverInfo{
		ID:  ProcessDriverID,
		New: NewProcessDriver,
	}
}

func (p *ProcessDriver) verifyConfig() error {
	if p.config.StartCmd == "" {
		return fmt.Errorf("startCmd not specified")
	}

	return nil
}

func (p *ProcessDriver) Provision(nodeDriver common.NodeDriver, repository common.DeploymentsRepository, loadName string) (common.DeploymentID, error) {
	resolved, err := common.ResolveExecPath(p.config.StartCmd, p.config.WorkingDir)
	if err != nil {
		return uuid.Nil, err
	}
	p.config.StartCmd = resolved

	// Check WorkingDir exists
	if p.config.WorkingDir != nil {
		if err := internal.DirExists(*p.config.WorkingDir); err != nil {
			return uuid.Nil, err
		}
	}

	// Create deployment in "provisioned" state
	did, err := repository.Create(loadName, p, common.DeploymentStatus{StatusCode: common.DeploymentStatusReady}, ProcessEntryMetadata{})
	if err != nil {
		slog.Error("ProcessDriver.Provision", "msg", "failed to create deployment", "error", err)
		return uuid.Nil, err
	}

	return did, nil
}

func (p *ProcessDriver) Start(repository common.DeploymentsRepository, deployment common.Deployment) error {
	var args []string
	if p.config.StartArgs != nil {
		args = strings.Fields(*p.config.StartArgs)
	}

	cmd := exec.Command(p.config.StartCmd, args...)

	if p.config.WorkingDir != nil {
		cmd.Dir = *p.config.WorkingDir
	}

	var group *common.ProcessGroup
	if !p.shallUseProcessName() {
		var err error
		group, err = newProcessGroup(cmd, processGroupName(deployment.ID))
		if err != nil {
			return common.SetDeploymentError(repository, deployment, "ProcessDriver.Start", "deployment", deployment.ID, "error", fmt.Sprintf("Failed to create process group: %v", err))
		}
		processGroups.Store(deployment.ID, group)
	}

	err := StartProcess(repository, deployment, cmd, "ProcessDriver.Start", group)

	if cmd.Process != nil {
		go func() {
			_ = cmd.Wait()
			cmd.Stdout.(*os.File).Close()
			cmd.Stderr.(*os.File).Close()
			if group != nil {
				if err := group.Kill(); err != nil {
					slog.Warn("ProcessDriver.Start", "msg", "failed to kill process group", "deployment", deployment.ID, "error", err)
				}
				releaseProcessGroup(deployment.ID)
			}
		}()
	} else if group != nil {
		releaseProcessGroup(deployment.ID)
	}

	return err
}

func StartProcess(repository common.DeploymentsRepository, deployment common.Deployment, cmd *exec.Cmd, caller string, group *common.ProcessGroup) error {
	config := configPkg.Get()
	if config == nil {
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", "cannot retrieve config")
	}

	stdoutPath := filepath.Join(config.DataPath, "logs", "ps", fmt.Sprintf("%s_stdout.log", deployment.LoadName))
	stderrPath := filepath.Join(config.DataPath, "logs", "ps", fmt.Sprintf("%s_stderr.log", deployment.LoadName))

	stdoutFile, err := common.CreateLogFile(stdoutPath, 0755)
	if err != nil {
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to create output log file: %v", err))
	}

	stderrFile, err := common.CreateLogFile(stderrPath, 0755)
	if err != nil {
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to create error log file: %v", err))
	}

	cmd.Env = os.Environ()
	cmd.Stdout = stdoutFile
	cmd.Stderr = stderrFile

	if err := cmd.Start(); err != nil {
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to start process: %v", err))
	}

	slog.Info(caller, "msg", "process started", "deployment", deployment.ID, "pid", cmd.Process.Pid)

	var createTime int64
	if group != nil {
		if err := group.Attach(cmd.Process.Pid); err != nil {
			_ = cmd.Process.Kill()
			return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to attach process group: %v", err))
		}
		if proc, err := process.NewProcess(int32(cmd.Process.Pid)); err == nil {
			createTime, _ = proc.CreateTime()
		}
	}

	// Update metadata with PID and file paths
	if err := common.UpdateDeploymentMetadata(repository, deployment.ID, func(metadata *ProcessEntryMetadata) error {
		metadata.Pid = cmd.Process.Pid
		metadata.StdoutPath = stdoutPath
		metadata.StderrPath = stderrPath
		metadata.CreateTime = createTime
		return nil
	}); err != nil {
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to update metadata: %v", err))
	}

	if err := repository.UpdateStatus(deployment.ID, common.DeploymentStatus{StatusCode: common.DeploymentStatusRunning}); err != nil {
		return err
	}

	return nil
}

func (p *ProcessDriver) Stop(repository common.DeploymentsRepository, deployment common.Deployment) error {
	var proc *process.Process
	var err error

	if p.shallUseProcessName() {
		name := filepath.Base(p.config.StartCmd)
		proc, err = retrieveProcessByName(name)
	} else {
		proc, err = retrieveProcess(deployment)
	}

	if err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Stop", "deployment", deployment.ID, "error", fmt.Errorf("process not found in store for deployment %s", deployment.ID))
	}

	if proc == nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Stop", "deployment", deployment.ID, "error", fmt.Errorf("process handle is nil for deployment %s", deployment.ID))
	}

	slog.Info("ProcessDriver.Stop", "msg", "stopping process", "deployment", deployment.ID, "pid", proc.Pid)

	if err := stopProcess(proc, p.StopSignal); err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Stop", "deployment", deployment.ID, "error", fmt.Errorf("failed to stop process with PID %d: %w", proc.Pid, err))
	}

	return nil
}

func (p *ProcessDriver) Kill(repository common.DeploymentsRepository, deployment common.Deployment) error {
	var proc *process.Process
	var err error

	if !p.shallUseProcessName() {
		defer killDeploymentProcessGroup(deployment)
	}

	if p.shallUseProcessName() {
		name := filepath.Base(p.config.StartCmd)
		proc, err = retrieveProcessByName(name)
	} else {
		proc, err = retrieveProcess(deployment)
	}

	if err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Kill", "deployment", deployment.ID, "error", fmt.Errorf("process not found in store for deployment %s", deployment.ID))
	}

	if proc == nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Kill", "deployment", deployment.ID, "error", fmt.Errorf("process handle is nil for deployment %s", deployment.ID))
	}

	slog.Info("ProcessDriver.Kill", "msg", "killing process", "deployment", deployment.ID, "pid", proc.Pid)

	if err := proc.Kill(); err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Kill", "deployment", deployment.ID, "error", fmt.Errorf("failed to send signal to process with PID %d: %w", proc.Pid, err))
	}

	return nil
}

func (p *ProcessDriver) Deprovision(repository common.DeploymentsRepository, deployment common.Deployment) error {
	slog.Info("ProcessDriver.Deprovision", "msg", "removing provisioned deployment", "deployment", deployment.ID)

	if deployment.Status.StatusCode == common.DeploymentStatusError {
		proc, _ := retrieveProcess(deployment)
		if proc != nil {
			_ = proc.Kill()
		}
		if !p.shallUseProcessName() {
			killDeploymentProcessGroup(deployment)
		}
	}
	releaseProcessGroup(deployment.ID)

	if err := repository.DeleteDeployment(deployment.ID); err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Stop", "deployment", deployment.ID, "error", fmt.Errorf("failed to delete deployment: %w", err))
	}

	return nil
}

func (p *ProcessDriver) Config() common.LoadDriverConfig {
	return common.LoadDriverConfig{Driver: ProcessDriverID, DriverConfig: p.config}
}

func (p *ProcessDriver) UpdateStatus(r common.DeploymentsRepository, d common.Deployment) (common.DeploymentStatus, error) {
	status := d.Status

	// Keep on error if it was on error status before
	if d.Status.StatusCode == common.DeploymentStatusError {
		return status, nil
	}

	var proc *process.Process
	var err error

	if p.shallUseProcessName() {
		name := filepath.Base(p.config.StartCmd)
		proc, err = retrieveProcessByName(name)
	} else {
		proc, err = retrieveProcess(d)
	}

	if err == process.ErrorProcessNotRunning {
		status.StatusCode = common.DeploymentStatusStopped
	} else if proc == nil {
		if err != nil {
			// Only log error and continue to update as stopped
			slog.Warn("ProcessDriver.UpdateStatus", "msg", "retrieve process failed", "error", err)
			status.StatusCode = common.DeploymentStatusStopped
		} else {
			// At this point, it is provisioned, running or stopped
			// so it should transition only to stop if it was running
			if d.Status.StatusCode == common.DeploymentStatusRunning {
				status.StatusCode = common.DeploymentStatusStopped
			}
		}
	} else {
		// Process might be running or defunct
		// Status code is stopped if it's defunct
		if defunct, _ := isDefunct(proc); defunct {
			status.StatusCode = common.DeploymentStatusStopped
		} else {
			status.StatusCode = common.DeploymentStatusRunning
		}
	}

	// Kill background processes left behind, e.g. when the process exited while the agent was down
	if !p.shallUseProcessName() && d.Status.StatusCode == common.DeploymentStatusRunning && status.StatusCode == common.DeploymentStatusStopped {
		killDeploymentProcessGroup(d)
		releaseProcessGroup(d.ID)
	}

	if err := r.UpdateStatus(d.ID, status); err != nil {
		slog.Error("ProcessDriver.UpdateStatus", "msg", "failed to update deployment status", "error", err)
		return common.DeploymentStatus{}, err
	}

	return status, nil
}

func (p *ProcessDriver) StreamStdout(repository common.DeploymentsRepository, deployment common.Deployment, w io.Writer) error {
	metadata, err := GetProcessMetadata(deployment)
	if err != nil {
		return err
	}

	if len(metadata.StdoutPath) == 0 {
		return fmt.Errorf("stdout path empty")
	}

	return common.TailFile(metadata.StdoutPath, w)
}

func (p *ProcessDriver) StreamStderr(repository common.DeploymentsRepository, deployment common.Deployment, w io.Writer) error {
	metadata, err := GetProcessMetadata(deployment)
	if err != nil {
		return err
	}

	if len(metadata.StderrPath) == 0 {
		return fmt.Errorf("stderr path empty")
	}

	return common.TailFile(metadata.StderrPath, w)
}

func (p *ProcessDriver) ReadStdout(repository common.DeploymentsRepository, deployment common.Deployment, offset int64) ([]byte, int64, error) {
	metadata, err := GetProcessMetadata(deployment)
	if err != nil {
		return nil, 0, err
	}

	if len(metadata.StdoutPath) == 0 {
		return nil, 0, fmt.Errorf("stdout path empty")
	}

	return common.ReadFileAt(metadata.StdoutPath, offset)
}

func (p *ProcessDriver) ReadStderr(repository common.DeploymentsRepository, deployment common.Deployment, offset int64) ([]byte, int64, error) {
	metadata, err := GetProcessMetadata(deployment)
	if err != nil {
		return nil, 0, err
	}

	if len(metadata.StderrPath) == 0 {
		return nil, 0, fmt.Errorf("stderr path empty")
	}

	return common.ReadFileAt(metadata.StderrPath, offset)
}

func retrieveProcess(deployment common.Deployment) (*process.Process, error) {
	metadata, err := GetProcessMetadata(deployment)
	if err != nil {
		return nil, nil
	}
	if metadata.Pid == 0 {
		return nil, nil
	}

	return common.RetrieveProcess(metadata.Pid)
}

// killDeploymentProcessGroup kills the process group of a deployment started with its own group
func killDeploymentProcessGroup(deployment common.Deployment) {
	metadata, err := GetProcessMetadata(deployment)
	if err != nil || metadata.Pid == 0 || metadata.CreateTime == 0 {
		return
	}

	if group, ok := processGroups.Load(deployment.ID); ok {
		if err := group.(*common.ProcessGroup).Kill(); err != nil {
			slog.Warn("ProcessDriver.killDeploymentProcessGroup", "msg", "failed to kill process group", "deployment", deployment.ID, "error", err)
		}
		return
	}

	// The pid might have been reused by an unrelated process
	if proc, err := process.NewProcess(int32(metadata.Pid)); err == nil {
		if createTime, err := proc.CreateTime(); err == nil && createTime != metadata.CreateTime {
			return
		}
	}

	group, err := common.OpenProcessGroup(processGroupName(deployment.ID), metadata.Pid)
	if err != nil {
		slog.Warn("ProcessDriver.killDeploymentProcessGroup", "msg", "process group not found, killing process tree", "deployment", deployment.ID, "error", err)
		if proc, err := common.RetrieveProcess(metadata.Pid); err == nil {
			for _, p := range common.ProcessTree(proc) {
				_ = p.Kill()
			}
		}
		return
	}
	defer group.Close()

	if err := group.Kill(); err != nil {
		slog.Warn("ProcessDriver.killDeploymentProcessGroup", "msg", "failed to kill process group", "deployment", deployment.ID, "error", err)
	}
}

func processGroupName(id common.DeploymentID) string {
	return fmt.Sprintf("realm-load-%s", id)
}

func releaseProcessGroup(id common.DeploymentID) {
	if group, ok := processGroups.LoadAndDelete(id); ok {
		_ = group.(*common.ProcessGroup).Close()
	}
}

func GetProcessMetadata(d common.Deployment) (*ProcessEntryMetadata, error) {
	var metadata ProcessEntryMetadata
	if tmp, err := json.Marshal(d.Metadata); err != nil {
		slog.Error("ProcessDriver.getMetadata", "error", "error on marshaling metadata", "deployment", d.ID)
		return nil, err
	} else {
		if err := json.Unmarshal(tmp, &metadata); err != nil {
			slog.Error("ProcessDriver.getMetadata", "error", "error on unmarshalling metadata", "deployment", d.ID)
			return nil, err
		}
	}
	return &metadata, nil
}

func isDefunct(p *process.Process) (bool, error) {
	statuses, err := p.Status()
	if err != nil {
		return false, err
	}
	if slices.Contains(statuses, process.Zombie) {
		return true, nil
	}
	return false, nil
}

func init() {
	_ = common.RegisterLoadDriver(&ProcessDriver{})
}
