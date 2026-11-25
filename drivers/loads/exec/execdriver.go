package process

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"unicode/utf16"

	"github.com/go-viper/mapstructure/v2"
	"github.com/google/uuid"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/drivers/loads/process"
	"github.com/bitomia/realm/internal"
)

const ExecDriverID common.LoadDriverID = "exec"

type ExecConfig struct {
	Cmd        string  `json:"cmd"`
	WorkingDir *string `json:"working_dir,omitempty"`
}

type ExecDriver struct {
	process.ProcessDriver
	config ExecConfig
}

func NewExecDriver(c any) (common.LoadDriver, error) {
	var config = ExecConfig{}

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

	driver := &ExecDriver{
		config: config,
	}

	if err := driver.verifyConfig(); err != nil {
		return nil, err
	}
	return driver, nil
}

func (s ExecDriver) ID() common.LoadDriverID {
	return ExecDriverID
}

func (s ExecDriver) Info() common.LoadDriverInfo {
	return common.LoadDriverInfo{
		ID:  ExecDriverID,
		New: NewExecDriver,
	}
}

func (s *ExecDriver) verifyConfig() error {
	if s.config.Cmd == "" {
		return fmt.Errorf("cmd not specified")
	}

	return nil
}

func (s *ExecDriver) Config() common.LoadDriverConfig {
	return common.LoadDriverConfig{Driver: ExecDriverID, DriverConfig: s.config}
}

func (s *ExecDriver) Provision(nodeDriver common.NodeDriver, repository common.DeploymentsRepository, loadName string) (common.DeploymentID, error) {
	if _, err := lookupShell(); err != nil {
		return uuid.Nil, err
	}

	if s.config.WorkingDir != nil {
		if err := internal.DirExists(*s.config.WorkingDir); err != nil {
			return uuid.Nil, err
		}
	}

	deployments, err := repository.GetByLoadAndStatus(loadName, common.DeploymentStatusRunning)
	if err != nil {
		slog.Error("ExecDriver.Provision", "msg", "Error on GetByLoadAndStatus", "error", err.Error())
		return uuid.Nil, err
	}

	if len(deployments) > 0 {
		return uuid.Nil, fmt.Errorf("load for ExecDriver already running: %s", loadName)
	}

	did, err := repository.Create(loadName, s, common.DeploymentStatus{StatusCode: common.DeploymentStatusReady}, process.ProcessEntryMetadata{})
	if err != nil {
		slog.Error("ExecDriver.Provision", "msg", "failed to create deployment", "error", err)
		return uuid.Nil, err
	}

	return did, nil
}

func (s *ExecDriver) Start(repository common.DeploymentsRepository, deployment common.Deployment) error {
	shell, err := lookupShell()
	if err != nil {
		return common.SetDeploymentError(repository, deployment, "ExecDriver.Start", "deployment", deployment.ID, "error", err)
	}

	cmd := exec.Command(shell, s.shellArgs()...)

	if s.config.WorkingDir != nil {
		cmd.Dir = *s.config.WorkingDir
	}

	if err := process.StartProcess(repository, deployment, cmd, "ExecDriver.Start"); err != nil {
		return err
	}
	if cmd.Process == nil {
		return fmt.Errorf("failed to start %s", s.config.Cmd)
	}

	waitErr := cmd.Wait()
	cmd.Stdout.(*os.File).Close()
	cmd.Stderr.(*os.File).Close()

	var exitErr *exec.ExitError
	if waitErr != nil && (!errors.As(waitErr, &exitErr) || exitErr.Exited()) {
		if err := common.SetDeploymentError(repository, deployment, "ExecDriver.Start", "deployment", deployment.ID, "error", waitErr); err != nil {
			return err
		}
		return fmt.Errorf("command failed: %w", waitErr)
	}

	slog.Info("ExecDriver.Start", "msg", "command completed", "deployment", deployment.ID)

	return repository.UpdateStatus(deployment.ID, common.DeploymentStatus{StatusCode: common.DeploymentStatusStopped})
}

func (s *ExecDriver) Stop(repository common.DeploymentsRepository, deployment common.Deployment) error {
	return s.signal(repository, deployment, "ExecDriver.Stop", false)
}

func (s *ExecDriver) Kill(repository common.DeploymentsRepository, deployment common.Deployment) error {
	return s.signal(repository, deployment, "ExecDriver.Kill", true)
}

func (s *ExecDriver) signal(repository common.DeploymentsRepository, deployment common.Deployment, caller string, kill bool) error {
	metadata, err := process.GetProcessMetadata(deployment)
	if err != nil || metadata.Pid == 0 {
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Errorf("process not found in store for deployment %s", deployment.ID))
	}

	proc, err := common.RetrieveProcess(metadata.Pid)
	if err != nil {
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Errorf("process %d not found: %w", metadata.Pid, err))
	}

	slog.Info(caller, "msg", "signaling process tree", "deployment", deployment.ID, "pid", metadata.Pid, "kill", kill)

	for _, p := range common.ProcessTree(proc) {
		if kill {
			err = p.Kill()
		} else {
			err = p.Terminate()
		}
		if err != nil && p.Pid == proc.Pid {
			return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", fmt.Errorf("failed to signal process %d: %w", p.Pid, err))
		}
	}

	return nil
}

func (s *ExecDriver) shellArgs() []string {
	if runtime.GOOS == "windows" {
		return []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowershellCommand(s.config.Cmd)}
	}

	return []string{"-c", s.config.Cmd}
}

func lookupShell() (string, error) {
	shells := []string{"sh"}
	if runtime.GOOS == "windows" {
		shells = []string{"powershell", "pwsh"}
	}

	for _, shell := range shells {
		if path, err := exec.LookPath(shell); err == nil {
			return path, nil
		}
	}

	return "", fmt.Errorf("shell not found: %v", shells)
}

// encodePowershellCommand encodes the command as base64 UTF-16LE
func encodePowershellCommand(cmd string) string {
	codes := utf16.Encode([]rune(cmd))
	buf := make([]byte, len(codes)*2)
	for i, c := range codes {
		binary.LittleEndian.PutUint16(buf[i*2:], c)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func init() {
	_ = common.RegisterLoadDriver(&ExecDriver{})
}
