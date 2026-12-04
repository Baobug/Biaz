package host

import (
	"bytes"
	"context"
	"encoding/json"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWindowsBatchArguments(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 空格 & !")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	binary, _ := os.Executable()
	raw, e := os.ReadFile(binary)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "helper.exe"), raw, 0700); e != nil {
		t.Fatal(e)
	}
	batch := filepath.Join(dir, "test.cmd")
	if e = os.WriteFile(batch, []byte("@\"%~dp0helper.exe\" -test.run=^TestHostHelper$ -- %*\r\n"), 0600); e != nil {
		t.Fatal(e)
	}
	args := []string{"中文 空格", "a&b", "literal%PATH%", "bang!value", `{"key":"value"}`, `{"key":"v&x"}`, `double "quoted" space`, `quote"&echo UNEXPECTED&"tail`, `end\`}
	cmd := exec.CommandContext(context.Background(), batch, args...)
	cmd.Env = append(os.Environ(), "BAIZ_HOST_TEST_HELPER=1")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if e = Run(cmd); e != nil {
		t.Fatal(e, stderr.String())
	}
	var got []string
	if e = json.Unmarshal(out.Bytes(), &got); e != nil || !reflect.DeepEqual(got, args) {
		t.Fatal("batch arguments changed", out.String(), e)
	}
}
func TestWindowsTreeHelper(t *testing.T) {
	mode := os.Getenv("BAIZ_TREE_MODE")
	if mode == "" {
		return
	}
	if mode == "sleep" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestWindowsTreeHelper$")
	if mode == "supervisor" {
		cmd.Env = SetEnv(os.Environ(), "BAIZ_TREE_MODE", "branch")
		if e := Run(cmd); e != nil {
			os.Exit(3)
		}
	} else {
		cmd.Env = SetEnv(os.Environ(), "BAIZ_TREE_MODE", "sleep")
		if e := cmd.Start(); e != nil {
			os.Exit(4)
		}
		_ = os.WriteFile(os.Getenv("BAIZ_TREE_PID"), []byte(strconv.Itoa(cmd.Process.Pid)), 0600)
		_ = cmd.Wait()
	}
	os.Exit(0)
}
func TestWindowsHostCrashReapsDescendants(t *testing.T) {
	file := filepath.Join(t.TempDir(), "grandchild.pid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsTreeHelper$")
	cmd.Env = append(os.Environ(), "BAIZ_TREE_MODE=supervisor", "BAIZ_TREE_PID="+file)
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := 0
	until := time.Now().Add(8 * time.Second)
	for time.Now().Before(until) {
		raw, _ := os.ReadFile(file)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if pid > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("supervised child failed to start")
	}
	_ = cmd.Process.Kill()
	until = time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if e != nil {
			return
		}
		var code uint32
		e = windows.GetExitCodeProcess(h, &code)
		windows.CloseHandle(h)
		if e == nil && code != 259 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("descendant survived supervisor crash")
}
