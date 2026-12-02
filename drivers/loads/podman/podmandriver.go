package podman

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/common/uuid"
)

const PodmanDriverID common.LoadDriverID = "podman"

// Podman API socket used when the load config does not set one
const DefaultSocket = "/run/podman/podman.sock"

// Labels attached to every container created by this driver
const (
	LabelLoad       = "realm.load"
	LabelDeployment = "realm.deployment"
)

// PodmanDriver runs loads as podman containers through the podman API socket.
//
// Unlike the containerd driver, stopped containers are kept until the next
// start or the deprovision so their logs remain available.
type PodmanDriver struct {
	config PodmanConfig
}

type PodmanEntryMetadata struct {
	ContainerName string  `json:"container_name"`
	IPAddress     *net.IP `json:"ip_address,omitempty"`
	GWAddress     *net.IP `json:"gw_address,omitempty"`
}

func NewPodmanDriver(c any) (common.LoadDriver, error) {
	config, err := decodeConfig(c)
	if err != nil {
		return nil, err
	}

	driver := &PodmanDriver{
		config: config,
	}

	if err := driver.verifyConfig(); err != nil {
		return nil, err
	}
	return driver, nil
}

func (p *PodmanDriver) ID() common.LoadDriverID {
	return PodmanDriverID
}

func (p *PodmanDriver) Info() common.LoadDriverInfo {
	return common.LoadDriverInfo{
		ID:  PodmanDriverID,
		New: NewPodmanDriver,
	}
}

func (p *PodmanDriver) verifyConfig() error {
	warnings, err := p.config.normalize()
	if err != nil {
		return err
	}
	for _, warning := range warnings {
		slog.Warn("PodmanDriver.Verify", "msg", warning)
	}
	return nil
}

func (p *PodmanDriver) Provision(nodeDriver common.NodeDriver, repository common.DeploymentsRepository, loadName string) (common.DeploymentID, error) {
	if nodeDriver == nil {
		err := fmt.Errorf("nil node driver")
		slog.Error("PodmanDriver.Provision", "error", err)
		return uuid.Nil, err
	}

	version, err := getPodmanVersion(p.config.Socket)
	if err != nil {
		err = fmt.Errorf("podman api not available at %s: %w", p.config.Socket, err)
		slog.Error("PodmanDriver.Provision", "error", err)
		return uuid.Nil, err
	}
	slog.Debug("PodmanDriver.Provision", "msg", "podman available", "version", version)

	client := newClient(p.config.Socket)
	defer client.close()

	if err := client.ensureImage(p.config.Image); err != nil {
		slog.Error("PodmanDriver.Provision", "error", err)
		return uuid.Nil, err
	}

	did, err := repository.Create(loadName, p, common.DeploymentStatus{StatusCode: common.DeploymentStatusReady}, PodmanEntryMetadata{})
	if err != nil {
		slog.Error("PodmanDriver.Provision", "msg", "failed to create deployment", "error", err)
		return uuid.Nil, err
	}

	return did, nil
}

func (p *PodmanDriver) Deprovision(repository common.DeploymentsRepository, deployment common.Deployment) error {
	slog.Info("PodmanDriver.Deprovision", "msg", "deprovisioning deployment", "deployment", deployment.ID)

	metadata, err := getPodmanMetadata(deployment)
	if err != nil {
		slog.Warn("PodmanDriver.Deprovision", "error", "error on retrieving metadata", "deployment", deployment.ID)
	} else if len(metadata.ContainerName) > 0 {
		client := newClient(p.config.Socket)
		defer client.close()

		if err := client.removeContainer(metadata.ContainerName); err != nil {
			slog.Warn("PodmanDriver.Deprovision", "msg", "failed to remove container. possible orphan container", "deploymentID", deployment.ID, "container", metadata.ContainerName, "error", err)
		}
	}

	if err := repository.DeleteDeployment(deployment.ID); err != nil {
		slog.Error("PodmanDriver.Deprovision", "msg", "failed to delete deployment", "deploymentID", deployment.ID, "error", err)

		return repository.UpdateStatus(deployment.ID, common.DeploymentStatus{StatusCode: common.DeploymentStatusError, Reason: fmt.Sprintf("failed to delete deployment: %s", err.Error())})
	}

	return nil
}

func (p *PodmanDriver) Start(repository common.DeploymentsRepository, deployment common.Deployment) error {
	metadata, err := getPodmanMetadata(deployment)
	if err != nil {
		return common.SetDeploymentError(repository, deployment, "PodmanDriver.Start", "deployment", deployment.ID, "error", err)
	}

	client := newClient(p.config.Socket)
	defer client.close()

	// Remove the container left by a previous run
	if len(metadata.ContainerName) > 0 {
		if err := client.removeContainer(metadata.ContainerName); err != nil {
			slog.Warn("PodmanDriver.Start", "msg", "failed to remove previous container", "container", metadata.ContainerName, "error", err)
		}
	}

	// Use loadName to create a unique container name
	containerName := fmt.Sprintf("%s-%s", deployment.LoadName, uuid.New())
	slog.Info("PodmanDriver.Start", "msg", "starting container", "container", containerName)

	if err := client.ensureImage(p.config.Image); err != nil {
		return common.SetDeploymentError(repository, deployment, "PodmanDriver.Start", "deployment", deployment.ID, "error", err)
	}

	for _, network := range p.config.Networks {
		if err := client.ensureNetwork(network); err != nil {
			return common.SetDeploymentError(repository, deployment, "PodmanDriver.Start", "deployment", deployment.ID, "error", err)
		}
	}

	labels := map[string]string{
		LabelLoad:       deployment.LoadName,
		LabelDeployment: deployment.ID.String(),
	}
	spec, err := buildSpec(containerName, labels, p.config)
	if err != nil {
		return common.SetDeploymentError(repository, deployment, "PodmanDriver.Start", "deployment", deployment.ID, "error", err)
	}

	if err := client.createContainer(spec); err != nil {
		return common.SetDeploymentError(repository, deployment, "PodmanDriver.Start", "deployment", deployment.ID, "error", err)
	}

	if err := client.startContainer(containerName); err != nil {
		if err := client.removeContainer(containerName); err != nil {
			slog.Error("PodmanDriver.Start", "msg", "remove container on rolling back failed", "container", containerName, "error", err)
		}
		return common.SetDeploymentError(repository, deployment, "PodmanDriver.Start", "deployment", deployment.ID, "error", err)
	}

	var ipAddress, gwAddress *net.IP
	if p.config.NetworkMode == "bridge" {
		if ipAddress, gwAddress, err = client.containerAddresses(containerName, p.config.primaryNetwork()); err != nil {
			slog.Warn("PodmanDriver.Start", "msg", "cannot retrieve container addresses", "container", containerName, "error", err)
		}
	}

	if err := common.UpdateDeploymentMetadata(repository, deployment.ID, func(metadata *PodmanEntryMetadata) error {
		metadata.ContainerName = containerName
		metadata.IPAddress = ipAddress
		metadata.GWAddress = gwAddress
		return nil
	}); err != nil {
		return err
	}

	if err := repository.UpdateStatus(deployment.ID, common.DeploymentStatus{StatusCode: common.DeploymentStatusRunning}); err != nil {
		slog.Error("PodmanDriver.Start", "msg", "failed to update deployment status", "error", err)
		return err
	}

	slog.Info("PodmanDriver.Start", "msg", "container started", "container", containerName)
	return nil
}

func (p *PodmanDriver) Stop(repository common.DeploymentsRepository, deployment common.Deployment) error {
	return p.halt(repository, deployment, "PodmanDriver.Stop", (*client).stopContainer)
}

func (p *PodmanDriver) Kill(repository common.DeploymentsRepository, deployment common.Deployment) error {
	return p.halt(repository, deployment, "PodmanDriver.Kill", (*client).killContainer)
}

func (p *PodmanDriver) halt(repository common.DeploymentsRepository, deployment common.Deployment, caller string, haltFn func(*client, string) error) error {
	metadata, err := getPodmanMetadata(deployment)
	if err != nil {
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", err)
	}

	if len(metadata.ContainerName) > 0 {
		client := newClient(p.config.Socket)
		defer client.close()

		if err := haltFn(client, metadata.ContainerName); err != nil && !isNotFound(err) {
			return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "container", metadata.ContainerName, "error", err)
		}
	}

	if err := repository.UpdateStatus(deployment.ID, common.DeploymentStatus{StatusCode: common.DeploymentStatusStopped}); err != nil {
		slog.Error(caller, "msg", "failed on status update", "deploymentID", deployment.ID, "error", err)
		return common.SetDeploymentError(repository, deployment, caller, "deployment", deployment.ID, "error", err)
	}

	slog.Info(caller, "msg", "container stopped", "deployment", deployment.ID, "container", metadata.ContainerName)
	return nil
}

func (p *PodmanDriver) UpdateStatus(r common.DeploymentsRepository, d common.Deployment) (common.DeploymentStatus, error) {
	metadata, err := getPodmanMetadata(d)
	if err != nil {
		return common.DeploymentStatus{StatusCode: common.DeploymentStatusError, Reason: err.Error()}, nil
	}

	if len(metadata.ContainerName) == 0 {
		return d.Status, nil
	}

	client := newClient(p.config.Socket)
	defer client.close()

	inspect, err := client.inspectContainer(metadata.ContainerName)
	if err != nil {
		if !isNotFound(err) {
			slog.Warn("PodmanDriver.UpdateStatus", "msg", "getting container status failed", "deployment", d.ID, "err", err)
			return d.Status, nil
		}
		if d.Status.StatusCode == common.DeploymentStatusReady || d.Status.StatusCode == common.DeploymentStatusStopped {
			return d.Status, nil
		}
		slog.Warn("PodmanDriver.UpdateStatus", "msg", "not found container status", "deployment", d.ID, "err", err)
		return common.DeploymentStatus{StatusCode: common.DeploymentStatusError, Reason: err.Error()}, nil
	}

	s, known := mapContainerStatus(inspect.State.Status)
	if !known {
		return d.Status, nil
	}

	if err := r.UpdateStatus(d.ID, s); err != nil {
		slog.Error("PodmanDriver.UpdateStatus", "msg", "failed to update deployment status", "error", err)
		return common.DeploymentStatus{}, err
	}

	return s, nil
}

// mapContainerStatus maps a podman container state to a deployment status.
// It returns false for transitional states
func mapContainerStatus(status string) (common.DeploymentStatus, bool) {
	switch status {
	case "created", "configured", "initialized":
		return common.DeploymentStatus{StatusCode: common.DeploymentStatusReady}, true
	case "running", "paused":
		return common.DeploymentStatus{StatusCode: common.DeploymentStatusRunning}, true
	case "exited", "stopped":
		return common.DeploymentStatus{StatusCode: common.DeploymentStatusStopped}, true
	default:
		return common.DeploymentStatus{}, false
	}
}

func (p *PodmanDriver) Config() common.LoadDriverConfig {
	return common.LoadDriverConfig{Driver: PodmanDriverID, DriverConfig: p.config}
}

func (p *PodmanDriver) StreamStdout(repository common.DeploymentsRepository, deployment common.Deployment, w io.Writer) error {
	return p.streamLogs(deployment, logStdout, w)
}

func (p *PodmanDriver) StreamStderr(repository common.DeploymentsRepository, deployment common.Deployment, w io.Writer) error {
	return p.streamLogs(deployment, logStderr, w)
}

func (p *PodmanDriver) ReadStdout(repository common.DeploymentsRepository, deployment common.Deployment, offset int64) ([]byte, int64, error) {
	return p.readLogs(deployment, logStdout, offset)
}

func (p *PodmanDriver) ReadStderr(repository common.DeploymentsRepository, deployment common.Deployment, offset int64) ([]byte, int64, error) {
	return p.readLogs(deployment, logStderr, offset)
}

func (p *PodmanDriver) streamLogs(deployment common.Deployment, stream logStream, w io.Writer) error {
	metadata, err := getPodmanMetadata(deployment)
	if err != nil {
		return err
	}
	if len(metadata.ContainerName) == 0 {
		return fmt.Errorf("container not started")
	}

	client := newClient(p.config.Socket)
	defer client.close()

	return client.streamLogs(metadata.ContainerName, stream, w)
}

func (p *PodmanDriver) readLogs(deployment common.Deployment, stream logStream, offset int64) ([]byte, int64, error) {
	metadata, err := getPodmanMetadata(deployment)
	if err != nil {
		return nil, 0, err
	}
	if len(metadata.ContainerName) == 0 {
		return nil, 0, fmt.Errorf("container not started")
	}

	client := newClient(p.config.Socket)
	defer client.close()

	return client.readLogs(metadata.ContainerName, stream, offset)
}

func getPodmanMetadata(d common.Deployment) (*PodmanEntryMetadata, error) {
	var metadata PodmanEntryMetadata
	if tmp, err := json.Marshal(d.Metadata); err != nil {
		slog.Error("PodmanDriver.getMetadata", "error", "error on marshaling metadata", "deployment", d.ID)
		return nil, err
	} else {
		if err := json.Unmarshal(tmp, &metadata); err != nil {
			slog.Error("PodmanDriver.getMetadata", "error", "error on unmarshalling metadata", "deployment", d.ID)
			return nil, err
		}
	}
	return &metadata, nil
}

func init() {
	_ = common.RegisterLoadDriver(&PodmanDriver{})
}
