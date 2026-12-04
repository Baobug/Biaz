// Package host owns platform-specific process, lock and tool conventions.
package host

import (
	"bytes"
	"errors"
	"os/exec"
	"sync"
	"time"
)

type Process struct {
	cmd   *exec.Cmd
	scope *processScope
	once  sync.Once
	err   error
}

// Start places a process into an owned group/job before it can execute user work.
func Start(cmd *exec.Cmd) (*Process, error) {
	// Descendants may inherit the output pipes after their direct parent exits.
	// Bound draining so Wait can close the owning scope and reclaim them.
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = time.Second
	}
	if err := prepareCommand(cmd); err != nil {
		return nil, err
	}
	scope, err := prepareScope(cmd)
	if err != nil {
		return nil, err
	}
	if cmd.Cancel != nil {
		cmd.Cancel = func() error { return scope.kill(cmd) }
	}
	if err = cmd.Start(); err != nil {
		scope.close(cmd)
		return nil, err
	}
	if err = scope.attach(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		scope.close(cmd)
		return nil, err
	}
	return &Process{cmd: cmd, scope: scope}, nil
}
func (p *Process) Kill() error { return p.scope.kill(p.cmd) }
func (p *Process) Wait() error {
	p.once.Do(func() { p.err = p.cmd.Wait(); p.scope.close(p.cmd) })
	return p.err
}
func Run(cmd *exec.Cmd) error {
	p, err := Start(cmd)
	if err != nil {
		return err
	}
	return p.Wait()
}

// RunServiceClient is for ADB clients that can start/reuse a user-wide daemon.
// That daemon must not inherit a temporary task's kill-on-close process job.
func RunServiceClient(cmd *exec.Cmd) error {
	if err := prepareCommand(cmd); err != nil {
		return err
	}
	hideWindow(cmd)
	return cmd.Run()
}

// Output and CombinedOutput preserve exec.Cmd output semantics while keeping
// the subprocess inside the same owned process scope as other temporary tools.
func Output(cmd *exec.Cmd) ([]byte, error) {
	if cmd.Stdout != nil {
		return nil, errors.New("host: Stdout already set")
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	captureError := cmd.Stderr == nil
	if captureError {
		cmd.Stderr = &stderr
	}
	err := Run(cmd)
	if exit, ok := err.(*exec.ExitError); ok && captureError {
		exit.Stderr = stderr.Bytes()
	}
	return stdout.Bytes(), err
}
func CombinedOutput(cmd *exec.Cmd) ([]byte, error) {
	if cmd.Stdout != nil || cmd.Stderr != nil {
		return nil, errors.New("host: output already set")
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := Run(cmd)
	return out.Bytes(), err
}
