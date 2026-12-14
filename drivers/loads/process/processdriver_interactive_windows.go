//go:build windows

package process

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/bitomia/realm/common"
)

const (
	interactiveSupported   = true
	interactiveDesktop     = `winsta0\default`
	wtsCurrentServerHandle = windows.Handle(0)
	noConsoleSession       = 0xFFFFFFFF
)

// startInteractive starts cmd in the session of the logged-in user.
func startInteractive(cmd *exec.Cmd, group *common.ProcessGroup) (*startedProcess, error) {
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return nil, fmt.Errorf("get agent session: %w", err)
	}

	// Start process directly if it's not session 0
	if session != 0 {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return &startedProcess{process: cmd.Process, wait: cmd.Wait}, nil
	}

	// Try to start the process for a logged-in user when it's session 0
	token, err := loggedInUserToken()
	if err != nil {
		return nil, err
	}
	defer token.Close()

	env, err := token.Environ(false)
	if err != nil {
		return nil, fmt.Errorf("create user environment: %w", err)
	}
	cmd.Env = env

	process, err := createProcessAsUser(token, cmd, group)
	if err != nil {
		return nil, err
	}

	return &startedProcess{
		process: process,
		wait: func() error {
			_, err := process.Wait()
			return err
		},
		inGroup: group != nil,
	}, nil
}

// loggedInUserToken returns a token for the logged-in user.
// The console session is preferred if not then the first active session is used.
func loggedInUserToken() (windows.Token, error) {
	if session := windows.WTSGetActiveConsoleSessionId(); session != noConsoleSession && session != 0 {
		if token, err := sessionUserToken(session); err == nil {
			return token, nil
		}
	}

	var sessions *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(wtsCurrentServerHandle, 0, 1, &sessions, &count); err != nil {
		return 0, fmt.Errorf("enumerate sessions: %w", err)
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(sessions)))

	for _, s := range unsafe.Slice(sessions, count) {
		if s.SessionID == 0 || s.State != windows.WTSActive {
			continue
		}
		if token, err := sessionUserToken(s.SessionID); err == nil {
			return token, nil
		}
	}

	return 0, errors.New("no logged in user found")
}

func sessionUserToken(session uint32) (windows.Token, error) {
	var token windows.Token
	if err := windows.WTSQueryUserToken(session, &token); err != nil {
		return 0, fmt.Errorf("query user token of session %d: %w", session, err)
	}
	defer token.Close()

	var primary windows.Token
	if err := windows.DuplicateTokenEx(token, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &primary); err != nil {
		return 0, fmt.Errorf("duplicate user token of session %d: %w", session, err)
	}

	return primary, nil
}

func createProcessAsUser(token windows.Token, cmd *exec.Cmd, group *common.ProcessGroup) (*os.Process, error) {
	appName, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return nil, err
	}
	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmd.Args))
	if err != nil {
		return nil, err
	}
	var dir *uint16
	if cmd.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(cmd.Dir); err != nil {
			return nil, err
		}
	}
	desktop, err := windows.UTF16PtrFromString(interactiveDesktop)
	if err != nil {
		return nil, err
	}
	env, err := createUnicodeEnvironment(cmd.Env)
	if err != nil {
		return nil, err
	}

	stdin, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	defer stdin.Close()

	stdout, ok := cmd.Stdout.(*os.File)
	if !ok {
		return nil, errors.New("stdout must be a file")
	}
	stderr, ok := cmd.Stderr.(*os.File)
	if !ok {
		return nil, errors.New("stderr must be a file")
	}

	// Only the standard handles are inherited, and they must be inheritable
	handles := make([]windows.Handle, 0, 3)
	defer func() {
		for _, h := range handles {
			_ = windows.CloseHandle(h)
		}
	}()
	current := windows.CurrentProcess()
	for _, f := range []*os.File{stdin, stdout, stderr} {
		var h windows.Handle
		if err := windows.DuplicateHandle(current, windows.Handle(f.Fd()), current, &h, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return nil, err
		}
		handles = append(handles, h)
	}

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return nil, err
	}

	si := &windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:        uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
			Desktop:   desktop,
			Flags:     windows.STARTF_USESTDHANDLES,
			StdInput:  handles[0],
			StdOutput: handles[1],
			StdErr:    handles[2],
		},
		ProcThreadAttributeList: attrs.List(),
	}
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED)

	var procInfo windows.ProcessInformation
	err = windows.CreateProcessAsUser(token, appName, cmdLine, nil, nil, true, flags|windows.CREATE_BREAKAWAY_FROM_JOB, &env[0], dir, &si.StartupInfo, &procInfo)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		err = windows.CreateProcessAsUser(token, appName, cmdLine, nil, nil, true, flags, &env[0], dir, &si.StartupInfo, &procInfo)
	}
	runtime.KeepAlive(handles)
	runtime.KeepAlive(si)
	if err != nil {
		return nil, fmt.Errorf("create process as user: %w", err)
	}
	defer windows.CloseHandle(procInfo.Thread)
	defer windows.CloseHandle(procInfo.Process)

	if group != nil {
		if err := group.AssignHandle(procInfo.Process); err != nil {
			_ = windows.TerminateProcess(procInfo.Process, 1)
			return nil, fmt.Errorf("assign process group: %w", err)
		}
	}

	// Open the process before resuming it, while our handle prevents its pid from being reused
	process, err := os.FindProcess(int(procInfo.ProcessId))
	if err != nil {
		_ = windows.TerminateProcess(procInfo.Process, 1)
		return nil, err
	}

	if _, err := windows.ResumeThread(procInfo.Thread); err != nil {
		_ = windows.TerminateProcess(procInfo.Process, 1)
		_ = process.Release()

		return nil, fmt.Errorf("resume process: %w", err)
	}

	return process, nil
}

func createUnicodeEnvironment(env []string) ([]uint16, error) {
	if len(env) == 0 {
		return []uint16{0, 0}, nil
	}

	var utf16Env []uint16
	for _, s := range env {
		for _, c := range s {
			if c == 0 {
				return nil, fmt.Errorf("environment variable %q contains NUL", s)
			}
		}
		utf16Env = append(utf16Env, utf16.Encode([]rune(s))...)
		utf16Env = append(utf16Env, 0)
	}
	return append(utf16Env, 0), nil
}
