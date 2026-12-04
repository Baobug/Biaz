package host

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type processScope struct {
	mu       sync.Mutex
	job      windows.Handle
	attached bool
}

func prepareScope(cmd *exec.Cmd) (*processScope, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW
	cmd.SysProcAttr.HideWindow = true
	return &processScope{job: job}, nil
}
func (s *processScope) attach(cmd *exec.Cmd) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if err = windows.AssignProcessToJobObject(s.job, process); err != nil {
		return fmt.Errorf("assign process job: %w", err)
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != uint32(cmd.Process.Pid) {
			continue
		}
		thread, e := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if e != nil {
			return e
		}
		_, e = windows.ResumeThread(thread)
		windows.CloseHandle(thread)
		if e != nil {
			return e
		}
		s.attached = true
		return nil
	}
	return fmt.Errorf("primary process thread not available: %w", err)
}
func (s *processScope) kill(cmd *exec.Cmd) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == 0 {
		return os.ErrProcessDone
	}
	err := windows.TerminateJobObject(s.job, 1)
	// Cancellation can arrive while exec.Start is returning a suspended process.
	if !s.attached && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	return err
}
func (s *processScope) close(cmd *exec.Cmd) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != 0 {
		windows.CloseHandle(s.job)
		s.job = 0
	}
}
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW, HideWindow: true}
}

// Batch scripts are parsed by cmd before their eventual native program parses
// argv. Simple tokens are safe in plain quotes, but cmd has no escape for a
// quote, percent or caret inside a quoted token; those keep the legacy double
// caret escape so the receiving CRT still sees the exact argument. Plain
// quoting matters for wrappers that inspect %~1 themselves (sdkmanager.bat):
// caret-escaped outer quotes leak into their argument parser.
func prepareCommand(cmd *exec.Cmd) error {
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = SystemEnvironment(cmd.Env)
	ext := strings.ToLower(filepath.Ext(cmd.Path))
	if ext != ".bat" && ext != ".cmd" {
		return nil
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	binary := filepath.Join(system, "cmd.exe")
	tokens := []string{escapeCmdMeta(cmd.Path)}
	for _, value := range cmd.Args[1:] {
		if strings.ContainsAny(value, "\x00\r\n") {
			return fmt.Errorf("batch argument contains control characters")
		}
		tokens = append(tokens, quoteBatchArgument(value))
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CmdLine = syscall.EscapeArg(binary) + ` /d /v:off /s /c "` + strings.Join(tokens, " ") + `"`
	cmd.Path = binary
	cmd.Args = []string{binary}
	return nil
}

func quoteBatchArgument(value string) string {
	// A trailing backslash would escape the closing quote for the receiving
	// CRT program, so keep CRT quoting for it.
	if !strings.ContainsAny(value, "\"!%^") && !strings.HasSuffix(value, `\`) {
		return `"` + value + `"`
	}
	return escapeCmdMeta(escapeCmdMeta(quoteWindowsArgument(value)))
}

func escapeCmdMeta(value string) string {
	var out strings.Builder
	for _, ch := range value {
		if strings.ContainsRune("()[]%!^\"`<>&|;, *?\t", ch) {
			out.WriteByte('^')
		}
		out.WriteRune(ch)
	}
	return out.String()
}
func hideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

func quoteWindowsArgument(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	slashes := 0
	for _, ch := range value {
		if ch == '\\' {
			slashes++
			continue
		}
		if ch == '"' {
			out.WriteString(strings.Repeat("\\", slashes*2+1))
			out.WriteRune(ch)
		} else {
			out.WriteString(strings.Repeat("\\", slashes))
			out.WriteRune(ch)
		}
		slashes = 0
	}
	out.WriteString(strings.Repeat("\\", slashes*2))
	out.WriteByte('"')
	return out.String()
}
