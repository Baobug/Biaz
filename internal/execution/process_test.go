//go:build darwin || linux

package execution

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestShellExitAndCancellation(t *testing.T) {
	root := t.TempDir()
	out, code, err := Shell(context.Background(), root, "printf local-fixture", []string{"PATH=/usr/bin:/bin"}, "success")
	if err != nil || code != 0 || !strings.Contains(out, "local-fixture") {
		t.Fatal(out, code, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _, err = Shell(ctx, root, "sleep 30", []string{"PATH=/usr/bin:/bin"}, "cancel")
	if err == nil {
		t.Fatal("process not cancelled")
	}
}
func TestOrphanWatchdogHelper(t *testing.T) {
	if os.Getenv("BAIZ2_WATCHDOG_HELPER") != "1" {
		return
	}
	root := os.Getenv("BAIZ2_WATCHDOG_ROOT")
	Shell(context.Background(), root, "echo $$ > child.pid; sleep 30", []string{"PATH=/usr/bin:/bin"}, "orphan")
	os.Exit(0)
}
func TestHostCrashTerminatesOwnedProcessGroup(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestOrphanWatchdogHelper$")
	cmd.Env = append(os.Environ(), "BAIZ2_WATCHDOG_HELPER=1", "BAIZ2_WATCHDOG_ROOT="+root)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var pid int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(filepath.Join(root, "child.pid"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if pid > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid <= 0 {
		t.Fatal("child did not start")
	}
	cmd.Process.Kill()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	syscall.Kill(pid, syscall.SIGKILL)
	t.Fatal("owned process survived host crash")
}
