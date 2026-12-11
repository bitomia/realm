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
	interactiveSupported = true

	// interactiveDesktop is the window station and desktop of the logged in user
	interactiveDesktop = `winsta0\default`

	wtsCurrentServerHandle = windows.Handle(0)
	noConsoleSession       = 0xFFFFFFFF
)

// inSessionZero reports whether the agent runs in session 0, e.g. as a service
func inSessionZero() (bool, error) {
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return false, fmt.Errorf("get agent session: %w", err)
	}
	return session == 0, nil
}

// startInteractive starts cmd in the session of the logged in user.
//
// When the agent already runs in a user session (not as a service), the process is started
// normally, since it already belongs to that session. When the agent runs in session 0,
// the process is created with the token of the logged in user on its interactive desktop.
func startInteractive(cmd *exec.Cmd, group *common.ProcessGroup) (*startedProcess, error) {
	sessionZero, err := inSessionZero()
	if err != nil {
		return nil, err
	}

	if !sessionZero {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return &startedProcess{process: cmd.Process, wait: cmd.Wait}, nil
	}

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

// loggedInUserToken returns a primary token of the logged in user.
// The console session is preferred; if nobody is logged in at the console
// (e.g. the user is connected through RDP), the first active session is used.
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

// createProcessAsUser starts cmd with the given token on the interactive desktop.
// exec.Cmd cannot be used because it does not allow setting the desktop of the new process.
// The process is created suspended so it is assigned to the group before it can spawn children.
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
	env, err := environmentBlock(cmd.Env)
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

	var pi windows.ProcessInformation
	err = windows.CreateProcessAsUser(token, appName, cmdLine, nil, nil, true, flags|windows.CREATE_BREAKAWAY_FROM_JOB, &env[0], dir, &si.StartupInfo, &pi)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		err = windows.CreateProcessAsUser(token, appName, cmdLine, nil, nil, true, flags, &env[0], dir, &si.StartupInfo, &pi)
	}
	runtime.KeepAlive(handles)
	runtime.KeepAlive(si)
	if err != nil {
		return nil, fmt.Errorf("create process as user: %w", err)
	}
	defer windows.CloseHandle(pi.Thread)
	defer windows.CloseHandle(pi.Process)

	if group != nil {
		if err := group.AssignHandle(pi.Process); err != nil {
			_ = windows.TerminateProcess(pi.Process, 1)
			return nil, fmt.Errorf("assign process group: %w", err)
		}
	}

	// Open the process before resuming it, while our handle prevents its pid from being reused
	process, err := os.FindProcess(int(pi.ProcessId))
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		return nil, err
	}

	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = process.Release()
		return nil, fmt.Errorf("resume process: %w", err)
	}

	return process, nil
}

// environmentBlock builds a unicode environment block for CreateProcessAsUser
func environmentBlock(env []string) ([]uint16, error) {
	if len(env) == 0 {
		return []uint16{0, 0}, nil
	}

	var block []uint16
	for _, s := range env {
		for _, c := range s {
			if c == 0 {
				return nil, fmt.Errorf("environment variable %q contains NUL", s)
			}
		}
		block = append(block, utf16.Encode([]rune(s))...)
		block = append(block, 0)
	}
	return append(block, 0), nil
}
