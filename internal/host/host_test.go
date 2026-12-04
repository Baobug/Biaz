package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFileLockLifetime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "锁 lock")
	a, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := os.OpenFile(path, os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	if e = TryLock(a); e != nil {
		t.Fatal(e)
	}
	if e = TryLock(b); e == nil {
		t.Fatal("concurrent lock acquired")
	}
	if e = Unlock(a); e != nil {
		t.Fatal(e)
	}
	if e = TryLock(b); e != nil {
		t.Fatal(e)
	}
	if e = b.Close(); e != nil {
		t.Fatal(e)
	}
	if e = TryLock(a); e != nil {
		t.Fatal("closing owner did not release lock", e)
	}
}
func TestHostHelper(t *testing.T) {
	if os.Getenv("BAIZ_HOST_TEST_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			json.NewEncoder(os.Stdout).Encode(os.Args[i+1:])
			os.Exit(0)
		}
	}
	if os.Getenv("BAIZ_HOST_TEST_ORPHAN") == "1" {
		binary, err := os.Executable()
		if err != nil {
			os.Exit(3)
		}
		child := exec.Command(binary, "-test.run=^TestHostHelper$")
		child.Env = SetEnv(SetEnv(os.Environ(), "BAIZ_HOST_TEST_ORPHAN", ""), "BAIZ_HOST_TEST_SLEEP", "1")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err = child.Start(); err != nil {
			os.Exit(4)
		}
		os.Exit(0)
	}
	if os.Getenv("BAIZ_HOST_TEST_SLEEP") == "1" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(2)
}
func TestProcessArgumentsAndCancellation(t *testing.T) {
	binary, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	args := []string{"空 格", "a&b", "literal%PATH%", "bang!value", `{"key":"value"}`}
	cmd := exec.CommandContext(context.Background(), binary, append([]string{"-test.run=^TestHostHelper$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "BAIZ_HOST_TEST_HELPER=1")
	out, e := Output(cmd)
	if e != nil {
		t.Fatal(e)
	}
	var got []string
	if e = json.Unmarshal(out, &got); e != nil || !reflect.DeepEqual(got, args) {
		t.Fatal(string(out), e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	cmd = exec.CommandContext(ctx, binary, "-test.run=^TestHostHelper$")
	cmd.Env = append(os.Environ(), "BAIZ_HOST_TEST_HELPER=1", "BAIZ_HOST_TEST_SLEEP=1")
	started := time.Now()
	if e = Run(cmd); e == nil || time.Since(started) > 5*time.Second {
		t.Fatal("process cancellation failed", e)
	}
}
func TestPlatformNamesAndWindowsPathRules(t *testing.T) {
	if got := ExecutableNames("windows", "sdkmanager"); !reflect.DeepEqual(got, []string{"sdkmanager.exe", "sdkmanager.bat", "sdkmanager.cmd", "sdkmanager"}) {
		t.Fatal(got)
	}
	if got := ExecutableNames("darwin", "java"); !reflect.DeepEqual(got, []string{"java"}) {
		t.Fatal(got)
	}
	for _, name := range []string{"CON", "nul.txt", "COM1", "file:stream", "name.", "name ", ".."} {
		if ValidateWindowsComponent(name) == nil {
			t.Fatal("unsafe Windows path accepted", name)
		}
	}
	for _, name := range []string{"资料 文件", "report.md", "company.txt"} {
		if e := ValidateWindowsComponent(name); e != nil {
			t.Fatal(name, e)
		}
	}
	if !strings.Contains(SDKDefaultRoot("windows", "home", "local"), filepath.Join("local", "Android", "Sdk")) {
		t.Fatal("wrong Windows SDK location")
	}
}

func TestProcessScopeBoundsInheritedOutputDrain(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestHostHelper$")
	cmd.Env = append(os.Environ(), "BAIZ_HOST_TEST_HELPER=1", "BAIZ_HOST_TEST_ORPHAN=1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	started := time.Now()
	err = Run(cmd)
	if !errors.Is(err, exec.ErrWaitDelay) || time.Since(started) > 4*time.Second {
		t.Fatalf("orphan output blocked scope cleanup: %v (%s)", err, time.Since(started))
	}
}
