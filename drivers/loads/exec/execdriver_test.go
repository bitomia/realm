package process

import (
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentConfig "github.com/bitomia/realm/agent/config"
	"github.com/bitomia/realm/common"
	configPkg "github.com/bitomia/realm/common/config"
	"github.com/bitomia/realm/drivers/loads/process"
)

type fakeRepository struct {
	common.DeploymentsRepository
	mu       sync.Mutex
	statuses []common.DeploymentStatus
	metadata any
}

func (r *fakeRepository) UpdateStatus(id common.DeploymentID, status common.DeploymentStatus) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statuses = append(r.statuses, status)
	return nil
}

func (r *fakeRepository) UpdateMetadata(id common.DeploymentID, updateFn func(metadata any) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return updateFn(&r.metadata)
}

func (r *fakeRepository) Statuses() []common.DeploymentStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.statuses)
}

func (r *fakeRepository) Metadata() any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.metadata
}

func TestNewExecDriverValidation(t *testing.T) {
	tests := []struct {
		name    string
		config  map[string]any
		wantErr bool
	}{
		{"cmd", map[string]any{"cmd": "echo hello"}, false},
		{"none", map[string]any{}, true},
		{"empty cmd", map[string]any{"cmd": ""}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := NewExecDriver(tt.config)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, ExecDriverID, d.ID())
			assert.Equal(t, ExecDriverID, d.Config().Driver)
		})
	}
}

func TestExecDriverShellArgs(t *testing.T) {
	d, err := NewExecDriver(map[string]any{"cmd": "echo hello"})
	require.NoError(t, err)

	if runtime.GOOS == "windows" {
		assert.Contains(t, d.(*ExecDriver).shellArgs(), "-EncodedCommand")
	} else {
		assert.Equal(t, []string{"-c", "echo hello"}, d.(*ExecDriver).shellArgs())
	}
}

func TestExecDriverRunsShell(t *testing.T) {
	shell, err := lookupShell()
	require.NoError(t, err)

	d, err := NewExecDriver(map[string]any{"cmd": "echo hello"})
	require.NoError(t, err)

	out, err := exec.Command(shell, d.(*ExecDriver).shellArgs()...).Output()
	require.NoError(t, err)
	assert.Contains(t, string(out), "hello")
}

func TestEncodePowershellCommand(t *testing.T) {
	// "ab" in UTF-16LE: 61 00 62 00
	assert.Equal(t, "YQBiAA==", encodePowershellCommand("ab"))
}

func TestExecDriverStartWaitsOnCompletion(t *testing.T) {
	agentConfig.Set(&configPkg.Config{DataPath: t.TempDir()})

	tests := []struct {
		name       string
		cmd        string
		wantErr    bool
		wantStatus common.DeploymentStatusCode
	}{
		{"success", "echo hello", false, common.DeploymentStatusStopped},
		{"failure", "echo hello; exit 3", true, common.DeploymentStatusError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := NewExecDriver(map[string]any{"cmd": tt.cmd})
			require.NoError(t, err)

			repo := &fakeRepository{}
			deployment := common.Deployment{ID: uuid.New(), LoadName: "exec-" + tt.name}

			err = d.Start(repo, deployment)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}

			require.Len(t, repo.statuses, 2)
			assert.Equal(t, common.DeploymentStatusRunning, repo.statuses[0].StatusCode)
			assert.Equal(t, tt.wantStatus, repo.statuses[1].StatusCode)

			metadata := repo.metadata.(process.ProcessEntryMetadata)
			assert.NotZero(t, metadata.Pid)
			stdout, err := os.ReadFile(metadata.StdoutPath)
			require.NoError(t, err)
			assert.Contains(t, string(stdout), "hello")
		})
	}
}
