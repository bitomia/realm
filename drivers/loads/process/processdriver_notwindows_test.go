//go:build !windows

package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	process "github.com/shirou/gopsutil/v4/process"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentConfig "github.com/bitomia/realm/agent/config"
	"github.com/bitomia/realm/common"
	configPkg "github.com/bitomia/realm/common/config"
	"github.com/bitomia/realm/internal/uuid"
)

type fakeRepository struct {
	common.DeploymentsRepository
	mu       sync.Mutex
	metadata any
}

func (r *fakeRepository) UpdateStatus(common.DeploymentID, common.DeploymentStatus) error {
	return nil
}

func (r *fakeRepository) UpdateMetadata(_ common.DeploymentID, updateFn func(metadata any) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return updateFn(&r.metadata)
}

func (r *fakeRepository) deployment(loadName string, status common.DeploymentStatusCode) common.Deployment {
	r.mu.Lock()
	defer r.mu.Unlock()
	return common.Deployment{ID: uuid.New(), LoadName: loadName, Metadata: r.metadata, Status: common.DeploymentStatus{StatusCode: status}}
}

// writeScript writes a script that starts a background sleep, writes its pid to a file and
// then runs the given foreground command
func writeScript(t *testing.T, foreground string) (string, string) {
	t.Helper()

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "load.sh")
	content := "#!/bin/sh\nsleep 30 &\necho $! > " + pidFile + ".tmp\nmv " + pidFile + ".tmp " + pidFile + "\n" + foreground + "\n"
	require.NoError(t, os.WriteFile(script, []byte(content), 0755))
	return script, pidFile
}

func readPid(t *testing.T, pidFile string) int {
	t.Helper()

	var data []byte
	require.Eventually(t, func() bool {
		var err error
		data, err = os.ReadFile(pidFile)
		return err == nil
	}, 2*time.Second, 20*time.Millisecond)

	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	return pid
}

func processGone(pid int) bool {
	proc, err := process.NewProcess(int32(pid))
	if err != nil {
		return true
	}
	defunct, _ := isDefunct(proc)
	return defunct
}

func startLoad(t *testing.T, config map[string]any) (*ProcessDriver, *fakeRepository, common.Deployment) {
	t.Helper()

	agentConfig.Set(&configPkg.Config{DataPath: t.TempDir()})

	d, err := NewProcessDriver(config)
	require.NoError(t, err)
	driver := d.(*ProcessDriver)

	repo := &fakeRepository{}
	deployment := common.Deployment{ID: uuid.New(), LoadName: "load-" + t.Name()}
	require.NoError(t, driver.Start(repo, deployment))

	return driver, repo, repo.deployment(deployment.LoadName, common.DeploymentStatusRunning)
}

func TestProcessDriverStopKillsBackgroundProcesses(t *testing.T) {
	script, pidFile := writeScript(t, "sleep 30")
	driver, repo, deployment := startLoad(t, map[string]any{"start_cmd": script})
	child := readPid(t, pidFile)

	require.NoError(t, driver.Stop(repo, deployment))

	assert.Eventually(t, func() bool { return processGone(child) }, 2*time.Second, 20*time.Millisecond)
}

func TestProcessDriverKillKillsProcessGroup(t *testing.T) {
	script, pidFile := writeScript(t, "trap '' TERM; sleep 30")
	driver, repo, deployment := startLoad(t, map[string]any{"start_cmd": script})
	child := readPid(t, pidFile)

	require.NoError(t, driver.Kill(repo, deployment))

	assert.Eventually(t, func() bool { return processGone(child) }, 2*time.Second, 20*time.Millisecond)
}

func TestProcessDriverUpdateStatusKillsOrphanedGroup(t *testing.T) {
	script, pidFile := writeScript(t, "exit 0")

	// Leader exits while nobody watches it, leaving its background child in the group
	cmd := exec.Command(script)
	_, err := common.NewProcessGroup(cmd)
	require.NoError(t, err)
	require.NoError(t, cmd.Run())
	child := readPid(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	require.False(t, processGone(child))

	d, err := NewProcessDriver(map[string]any{"start_cmd": script})
	require.NoError(t, err)
	deployment := common.Deployment{
		ID:       uuid.New(),
		Status:   common.DeploymentStatus{StatusCode: common.DeploymentStatusRunning},
		Metadata: ProcessEntryMetadata{Pid: cmd.Process.Pid, CreateTime: 1},
	}

	status, err := d.(*ProcessDriver).UpdateStatus(&fakeRepository{}, deployment)
	require.NoError(t, err)

	assert.Equal(t, common.DeploymentStatusStopped, status.StatusCode)
	assert.Eventually(t, func() bool { return processGone(child) }, 2*time.Second, 20*time.Millisecond)
}

func TestProcessDriverUseProcessNameKeepsBackgroundProcesses(t *testing.T) {
	script, pidFile := writeScript(t, "exit 0")
	_, _, deployment := startLoad(t, map[string]any{"start_cmd": script, "use_process_name": true})
	child := readPid(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })

	metadata, err := GetProcessMetadata(deployment)
	require.NoError(t, err)
	assert.Zero(t, metadata.CreateTime)

	// Leader has exited and been reaped; the launched process must survive
	time.Sleep(300 * time.Millisecond)
	assert.False(t, processGone(child))
}
