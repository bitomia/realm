package process

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/go-viper/mapstructure/v2"

	configPkg "github.com/bitomia/realm/agent/config"
	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/common/uuid"
	"github.com/bitomia/realm/internal"
	"github.com/bitomia/realm/internal/proc"
)

const ProcessDriverID common.LoadDriverID = "process"

var processGroups sync.Map

type ProcessConfig struct {
	StartCmd       string  `json:"start_cmd"`
	StartArgs      *string `json:"start_args,omitempty"`
	WorkingDir     *string `json:"working_dir,omitempty"`
	StopSignal     *string `json:"stop_signal,omitempty"`
	UseProcessName *bool   `json:"use_process_name,omitempty"`
	// Interactive starts the process in the session of the logged in user (Windows only)
	Interactive *bool `json:"interactive,omitempty"`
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
			return nil, fmt.Errorf("invalid stop_signal %q", *config.StopSignal)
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
		return fmt.Errorf("start_cmd not specified")
	}

	return nil
}

func (p *ProcessDriver) Provision(nodeDriver common.NodeDriver, repository common.DeploymentsRepository, loadName string) (common.DeploymentID, error) {
	if p.isInteractive() && !interactiveSupported {
		return uuid.Nil, fmt.Errorf("interactive is only supported on windows")
	}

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

	wait, err := StartProcess(repository, deployment, cmd, "ProcessDriver.Start", group, p.isInteractive())

	if wait != nil {
		go func() {
			_ = wait()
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

type startedProcess struct {
	process *os.Process
	wait    func() error
	inGroup bool
}

func StartProcess(repository common.DeploymentsRepository, deployment common.Deployment, cmd *exec.Cmd, caller string, group *common.ProcessGroup, interactive bool) (func() error, error) {
	config := configPkg.Get()
	if config == nil {
		return nil, common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", "cannot retrieve config")
	}

	stdoutPath := filepath.Join(config.DataPath, "logs", "ps", fmt.Sprintf("%s_stdout.log", deployment.LoadName))
	stderrPath := filepath.Join(config.DataPath, "logs", "ps", fmt.Sprintf("%s_stderr.log", deployment.LoadName))

	stdoutFile, err := common.CreateLogFile(stdoutPath, 0755)
	if err != nil {
		return nil, common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to create output log file: %v", err))
	}

	stderrFile, err := common.CreateLogFile(stderrPath, 0755)
	if err != nil {
		stdoutFile.Close()
		return nil, common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to create error log file: %v", err))
	}

	cmd.Env = os.Environ()
	cmd.Stdout = stdoutFile
	cmd.Stderr = stderrFile

	var started *startedProcess
	if interactive {
		slog.Info(caller, "msg", "starting interactive process", "deployment", deployment.ID)
		started, err = startInteractive(cmd, group)
	} else if err = cmd.Start(); err == nil {
		slog.Info(caller, "msg", "non-interactive process started", "deployment", deployment.ID)		
		started = &startedProcess{process: cmd.Process, wait: cmd.Wait}
	}
	if err != nil {
		stdoutFile.Close()
		stderrFile.Close()
		return nil, common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to start process: %v", err))
	}
	pid := started.process.Pid

	slog.Info(caller, "msg", "process started", "deployment", deployment.ID, "pid", pid, "interactive", interactive)

	var createTime int64
	if group != nil {
		if !started.inGroup {
			if err := group.Attach(pid); err != nil {
				_ = started.process.Kill()
				return started.wait, common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to attach process group: %v", err))
			}
		}
		if target, err := proc.New(int32(pid)); err == nil {
			createTime, _ = target.CreateTime()
		}
	}

	// Update metadata with PID and file paths
	if err := common.UpdateDeploymentMetadata(repository, deployment.ID, func(metadata *ProcessEntryMetadata) error {
		metadata.Pid = pid
		metadata.StdoutPath = stdoutPath
		metadata.StderrPath = stderrPath
		metadata.CreateTime = createTime
		return nil
	}); err != nil {
		return started.wait, common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Sprintf("Failed to update metadata: %v", err))
	}

	if err := repository.UpdateStatus(deployment.ID, common.DeploymentStatus{StatusCode: common.DeploymentStatusRunning}); err != nil {
		return started.wait, err
	}

	return started.wait, nil
}

func (p *ProcessDriver) Stop(repository common.DeploymentsRepository, deployment common.Deployment) error {
	var target *proc.Process
	var err error

	if p.shallUseProcessName() {
		name := filepath.Base(p.config.StartCmd)
		target, err = retrieveProcessByName(name)
	} else {
		target, err = retrieveProcess(deployment)
	}

	if err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Stop", "deployment", deployment.ID, "error", fmt.Errorf("process not found in store for deployment %s", deployment.ID))
	}

	if target == nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Stop", "deployment", deployment.ID, "error", fmt.Errorf("process handle is nil for deployment %s", deployment.ID))
	}

	slog.Info("ProcessDriver.Stop", "msg", "stopping process", "deployment", deployment.ID, "pid", target.Pid)

	if err := stopProcess(target, p.StopSignal); err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Stop", "deployment", deployment.ID, "error", fmt.Errorf("failed to stop process with PID %d: %w", target.Pid, err))
	}

	return nil
}

func (p *ProcessDriver) Kill(repository common.DeploymentsRepository, deployment common.Deployment) error {
	var target *proc.Process
	var err error

	if !p.shallUseProcessName() {
		defer killDeploymentProcessGroup(deployment)
	}

	if p.shallUseProcessName() {
		name := filepath.Base(p.config.StartCmd)
		target, err = retrieveProcessByName(name)
	} else {
		target, err = retrieveProcess(deployment)
	}

	if err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Kill", "deployment", deployment.ID, "error", fmt.Errorf("process not found in store for deployment %s", deployment.ID))
	}

	if target == nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Kill", "deployment", deployment.ID, "error", fmt.Errorf("process handle is nil for deployment %s", deployment.ID))
	}

	slog.Info("ProcessDriver.Kill", "msg", "killing process", "deployment", deployment.ID, "pid", target.Pid)

	if err := target.Kill(); err != nil {
		return common.SetDeploymentError(repository, deployment, "ProcessDriver.Kill", "deployment", deployment.ID, "error", fmt.Errorf("failed to send signal to process with PID %d: %w", target.Pid, err))
	}

	return nil
}

func (p *ProcessDriver) Deprovision(repository common.DeploymentsRepository, deployment common.Deployment) error {
	slog.Info("ProcessDriver.Deprovision", "msg", "removing provisioned deployment", "deployment", deployment.ID)

	if deployment.Status.StatusCode == common.DeploymentStatusError {
		target, _ := retrieveProcess(deployment)
		if target != nil {
			_ = target.Kill()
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

	var target *proc.Process
	var err error

	if p.shallUseProcessName() {
		name := filepath.Base(p.config.StartCmd)
		target, err = retrieveProcessByName(name)
	} else {
		target, err = retrieveProcess(d)
	}

	if err == proc.ErrNotRunning {
		status.StatusCode = common.DeploymentStatusStopped
	} else if target == nil {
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
		if defunct, _ := isDefunct(target); defunct {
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

func retrieveProcess(deployment common.Deployment) (*proc.Process, error) {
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
	if target, err := proc.New(int32(metadata.Pid)); err == nil {
		if createTime, err := target.CreateTime(); err == nil && createTime != metadata.CreateTime {
			return
		}
	}

	group, err := common.OpenProcessGroup(processGroupName(deployment.ID), metadata.Pid)
	if err != nil {
		slog.Warn("ProcessDriver.killDeploymentProcessGroup", "msg", "process group not found, killing process tree", "deployment", deployment.ID, "error", err)
		if target, err := common.RetrieveProcess(metadata.Pid); err == nil {
			for _, p := range common.ProcessTree(target) {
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

func isDefunct(p *proc.Process) (bool, error) {
	status, err := p.Status()
	if err != nil {
		return false, err
	}
	return status == proc.Zombie, nil
}

func init() {
	_ = common.RegisterLoadDriver(&ProcessDriver{})
}
