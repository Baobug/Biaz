//go:build darwin || linux

package host

import (
	"os"
	"os/exec"
	"syscall"
)

type processScope struct{}

func prepareCommand(cmd *exec.Cmd) error { return nil }
func prepareScope(cmd *exec.Cmd) (*processScope, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	return &processScope{}, nil
}
func (*processScope) attach(*exec.Cmd) error { return nil }
func (*processScope) kill(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return os.ErrProcessDone
	}
	return err
}
func (s *processScope) close(cmd *exec.Cmd) { _ = s.kill(cmd) }

// Detach is for user-managed AVD instances, not temporary task commands.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func hideWindow(*exec.Cmd) {}
