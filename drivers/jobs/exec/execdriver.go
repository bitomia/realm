package exec

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/go-viper/mapstructure/v2"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/internal"
)

const ExecDriverID common.JobDriverID = "exec"

type ExecConfig struct {
	Cmd        string           `json:"cmd"`
	WorkingDir *string          `json:"working_dir,omitempty"`
	Timeout    *common.Duration `json:"timeout,omitempty"`
}

type ExecDriver struct {
	config ExecConfig
	shell  string
}

func (s ExecDriver) ID() common.JobDriverID {
	return ExecDriverID
}

func (s ExecDriver) Info() common.JobDriverInfo {
	return common.JobDriverInfo{
		ID: ExecDriverID,
		New: func(c any) (common.JobDriver, error) {
			var config = ExecConfig{}

			decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
				TagName:    "json",
				Result:     &config,
				DecodeHook: mapstructure.TextUnmarshallerHookFunc(),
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
		},
	}
}

func (s *ExecDriver) verifyConfig() error {
	shell, err := lookupShell()
	if err != nil {
		return fmt.Errorf("lookupShell failed: %v", err)
	}

	s.shell = shell
	if s.config.Cmd == "" {
		return fmt.Errorf("cmd not specified")
	}

	if s.config.WorkingDir != nil {
		if err := internal.DirExists(*s.config.WorkingDir); err != nil {
			return err
		}
	}

	return nil
}

func (s *ExecDriver) Config() common.JobDriverConfig {
	return common.JobDriverConfig{Driver: ExecDriverID, DriverConfig: s.config}
}

func (s *ExecDriver) Run(ctx context.Context, w common.JobResultWriter, args ...string) error {
	slog.Info("ExecDriver.Run", "msg", "command run started", "args", args)

	shellArgs, err := s.shellArgs(args)
	if err != nil {
		return err
	}

	if s.config.Timeout != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*s.config.Timeout))
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, s.shell, shellArgs...)
	if s.config.WorkingDir != nil {
		cmd.Dir = *s.config.WorkingDir
	}
	cmd.Env = os.Environ()

	group, err := newProcessGroup(cmd)
	if err != nil {
		return fmt.Errorf("failed to create process group: %v", err)
	}
	defer group.Close()

	cmd.Cancel = group.Kill
	// Background processes may keep stdout/stderr open after the shell exits
	cmd.WaitDelay = 5 * time.Second

	var mu sync.Mutex
	stdout := &lineWriter{mu: &mu, emit: w.WriteValue}
	stderr := &lineWriter{mu: &mu, emit: w.WriteStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start process: %v", err)
	}

	if err := group.Attach(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("failed to attach process to group: %v", err)
	}
	if ctx.Err() != nil {
		_ = group.Kill()
	}

	waitErr := cmd.Wait()
	if err := group.Kill(); err != nil {
		slog.Warn("ExecDriver.Run", "msg", "failed to kill process group", "err", err)
	}
	_ = stdout.Flush()
	_ = stderr.Flush()

	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("command aborted: %w", ctxErr)
	}
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		slog.Warn("ExecDriver.Run", "msg", "background processes killed after command exit", "args", args)
	} else if waitErr != nil {
		return fmt.Errorf("command wait failed: %w", waitErr)
	}

	slog.Info("ExecDriver.Run", "msg", "command run completed", "args", args)

	return nil
}

type lineWriter struct {
	mu   *sync.Mutex
	emit func(string) error
	buf  []byte
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := l.buf[:i]
		l.buf = l.buf[i+1:]
		if err := l.write(line); err != nil {
			return 0, err
		}
	}
}

func (l *lineWriter) Flush() error {
	if len(l.buf) == 0 {
		return nil
	}
	line := l.buf
	l.buf = nil
	return l.write(line)
}

func (l *lineWriter) write(line []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.emit(strings.TrimSuffix(string(line), "\r"))
}

func (s *ExecDriver) shellArgs(args []string) ([]string, error) {
	if runtime.GOOS == "windows" {
		if len(args) > 0 {
			return nil, fmt.Errorf("arguments are not supported on windows")
		}
		// Progress records and errors are written to stderr as CLIXML by default
		cmd := "$ProgressPreference='SilentlyContinue'; " + s.config.Cmd
		return []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-OutputFormat", "Text", "-EncodedCommand", encodePowershellCommand(cmd)}, nil
	}

	return append([]string{"-c", s.config.Cmd, "sh"}, args...), nil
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
	_ = common.RegisterJobDriver(&ExecDriver{})
}
