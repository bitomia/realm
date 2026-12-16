package exec

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/internal/proc"
)

func newExecDriver(t *testing.T, config map[string]any) *ExecDriver {
	t.Helper()

	d, err := (&ExecDriver{}).Info().New(config)
	require.NoError(t, err)
	return d.(*ExecDriver)
}

func runExec(t *testing.T, ctx context.Context, d *ExecDriver, args ...string) ([]common.JobResult, error) {
	t.Helper()

	rec := httptest.NewRecorder()
	err := d.Run(ctx, common.NewJobResultWriter(rec), args...)

	var results []common.JobResult
	decoder := json.NewDecoder(rec.Body)
	for decoder.More() {
		var result common.JobResult
		require.NoError(t, decoder.Decode(&result))
		results = append(results, result)
	}
	return results, err
}

func values(results []common.JobResult) []string {
	var out []string
	for _, r := range results {
		if r.Value != nil {
			out = append(out, *r.Value)
		}
	}
	return out
}

func stderrs(results []common.JobResult) []string {
	var out []string
	for _, r := range results {
		if r.Stderr != nil {
			out = append(out, *r.Stderr)
		}
	}
	return out
}

func skipOnWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh syntax")
	}
}

func TestExecDriverInfoValidation(t *testing.T) {
	tests := []struct {
		name    string
		config  map[string]any
		wantErr bool
	}{
		{"cmd", map[string]any{"cmd": "echo hello"}, false},
		{"none", map[string]any{}, true},
		{"empty cmd", map[string]any{"cmd": ""}, true},
		{"working dir", map[string]any{"cmd": "echo hello", "working_dir": t.TempDir()}, false},
		{"missing working dir", map[string]any{"cmd": "echo hello", "working_dir": "/nonexistent/realm"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := (&ExecDriver{}).Info().New(tt.config)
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
	d := newExecDriver(t, map[string]any{"cmd": "echo hello"})

	args, err := d.shellArgs([]string{"a", "b"})
	if runtime.GOOS == "windows" {
		assert.Error(t, err)
		return
	}
	require.NoError(t, err)
	assert.Equal(t, []string{"-c", "echo hello", "sh", "a", "b"}, args)
}

func TestEncodePowershellCommand(t *testing.T) {
	// "ab" in UTF-16LE: 61 00 62 00
	assert.Equal(t, "YQBiAA==", encodePowershellCommand("ab"))
}

func TestExecDriverRunPowershellCleanStderr(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("uses powershell")
	}

	d := newExecDriver(t, map[string]any{"cmd": "Write-Progress -Activity test; echo hello"})
	results, err := runExec(t, t.Context(), d)

	require.NoError(t, err)
	assert.Equal(t, []string{"hello"}, values(results))
	assert.Empty(t, stderrs(results))
}

func TestExecDriverRunStreamsOutput(t *testing.T) {
	skipOnWindows(t)

	d := newExecDriver(t, map[string]any{"cmd": "echo one; echo two; echo oops >&2; printf last"})
	results, err := runExec(t, t.Context(), d)

	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two", "last"}, values(results))
	assert.Equal(t, []string{"oops"}, stderrs(results))
	for _, r := range results {
		assert.Nil(t, r.Err)
	}
}

func TestExecDriverRunPassesArguments(t *testing.T) {
	skipOnWindows(t)

	d := newExecDriver(t, map[string]any{"cmd": `echo "$1-$2"`})
	results, err := runExec(t, t.Context(), d, "foo", "bar")

	require.NoError(t, err)
	assert.Equal(t, []string{"foo-bar"}, values(results))
}

func TestExecDriverRunWorkingDir(t *testing.T) {
	skipOnWindows(t)

	dir := t.TempDir()
	d := newExecDriver(t, map[string]any{"cmd": "pwd -P", "working_dir": dir})
	results, err := runExec(t, t.Context(), d)

	require.NoError(t, err)
	require.Len(t, values(results), 1)
	assert.True(t, strings.HasSuffix(values(results)[0], dir) || strings.HasSuffix(dir, values(results)[0]))
}

func TestExecDriverRunNonZeroExit(t *testing.T) {
	skipOnWindows(t)

	d := newExecDriver(t, map[string]any{"cmd": "echo hello; exit 3"})
	results, err := runExec(t, t.Context(), d)

	assert.Error(t, err)
	assert.Equal(t, []string{"hello"}, values(results))
}

func TestExecDriverRunLongLine(t *testing.T) {
	skipOnWindows(t)

	d := newExecDriver(t, map[string]any{"cmd": "head -c 200000 /dev/zero | tr '\\0' a; echo; echo done"})
	results, err := runExec(t, t.Context(), d)

	require.NoError(t, err)
	require.Len(t, values(results), 2)
	assert.Len(t, values(results)[0], 200000)
	assert.Equal(t, "done", values(results)[1])
}

func assertProcessGone(t *testing.T, pid string) {
	t.Helper()

	n, err := strconv.Atoi(pid)
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
		exists, err := proc.Exists(int32(n))
		if err != nil || !exists {
			return true
		}
		p, err := proc.New(int32(n))
		if err != nil {
			return true
		}
		status, err := p.Status()
		return err != nil || status == proc.Zombie
	}, 2*time.Second, 50*time.Millisecond)
}

func TestExecDriverRunTimeoutKillsProcessGroup(t *testing.T) {
	skipOnWindows(t)

	d := newExecDriver(t, map[string]any{"cmd": "sleep 30 & echo $!; sleep 30", "timeout": "200ms"})

	start := time.Now()
	results, err := runExec(t, t.Context(), d)

	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
	require.Len(t, values(results), 1)
	assertProcessGone(t, values(results)[0])
}

func TestExecDriverRunKillsBackgroundProcesses(t *testing.T) {
	skipOnWindows(t)

	d := newExecDriver(t, map[string]any{"cmd": "sleep 30 & echo $!"})
	results, err := runExec(t, t.Context(), d)

	require.NoError(t, err)
	require.Len(t, values(results), 1)
	assertProcessGone(t, values(results)[0])
}

func TestExecDriverRunCancelled(t *testing.T) {
	skipOnWindows(t)

	d := newExecDriver(t, map[string]any{"cmd": "sleep 30"})
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := runExec(t, ctx, d)

	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
}
