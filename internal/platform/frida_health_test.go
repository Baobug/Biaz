package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"baiz/internal/device"
)

// Windows runs native images or cmd wrappers only, so POSIX shell fixtures get
// an equivalent batch file. Batch files need CRLF for multi-line blocks.
func writeHostFixture(t *testing.T, dir, name, posix, batch string) string {
	t.Helper()
	content, ext := posix, ""
	if runtime.GOOS == "windows" {
		content, ext = batch, ".bat"
		content = strings.ReplaceAll(content, "\r\n", "\n")
		content = strings.ReplaceAll(content, "\n", "\r\n")
	}
	path := filepath.Join(dir, name+ext)
	if err := os.WriteFile(path, []byte(content), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

type fridaHealthRunner struct {
	calls        []string
	sum, version string
}

func TestHookExitPreservesDiagnosticsAndIndependentDebuggerHealth(t *testing.T) {
	for _, tc := range []struct {
		name, diagnostic, debugger string
		code                       int
	}{
		{"detached", "Process terminated: synthetic target session", "ready", 7},
		{"protocol", "ProtocolError: synthetic transport failure", "blocked", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			p := executionProject(t, s, testProject(t, s))
			task := runtimeTask(t, s, p)
			di, err := NewDeviceIntegration(s, "fake-adb", "", device.Options{Runner: &labRunner{}, Resolver: func(_, c string) (string, error) { return c, nil }})
			if err != nil {
				t.Fatal(err)
			}
			defer di.Close()
			lab, err := di.manager.AcquireLab(context.Background(), p.DeviceSerial)
			if err != nil {
				t.Fatal(err)
			}
			defer lab.Close()
			rt := NewRuntimeIntegration(s)
			defer rt.Close()
			client := writeHostFixture(t, t.TempDir(), "fixture-frida",
				fmt.Sprintf("#!/bin/sh\nprintf 'BAIZ2_OBSERVE:{\"Kind\":\"ready\"}\\n'\nprintf '%%s\\n' '%s'\nexit %d\n", tc.diagnostic, tc.code),
				fmt.Sprintf("@echo off\necho BAIZ2_OBSERVE:{\"Kind\":\"ready\"}\necho %s\nexit /b %d\n", tc.diagnostic, tc.code))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			d := &runtimeDevice{rt: rt, t: task, lab: lab, ctx: ctx, cancel: cancel, vpnReady: true, lastHeartbeat: time.Now(), fridaArtifact: &runtimeFridaArtifact{Client: client}, state: DeviceCaptureState{Status: "ready", Preparation: "ready", Debugger: "ready", Package: "com.synthetic.fixture"}}
			if err := d.hook(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-d.hookDone:
			case <-time.After(3 * time.Second):
				t.Fatal("observer process was not reclaimed")
			}
			state := d.status()
			if state.Hook != "blocked" || state.Debugger != tc.debugger || !strings.Contains(state.HookError, tc.diagnostic) || !strings.Contains(state.HookError, fmt.Sprintf("exit %d", tc.code)) {
				t.Fatal("observer failure was lost or invalidated unrelated capability", state)
			}
			if tc.debugger == "ready" && state.DebugError != "" {
				t.Fatal("a healthy server was marked as failed", state.DebugError)
			}
		})
	}
}

func (r *fridaHealthRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	command := strings.Join(args[2:], " ")
	r.calls = append(r.calls, command)
	switch {
	case command == "get-state":
		return []byte("device"), nil
	case command == "shell getprop ro.kernel.qemu":
		return []byte("1"), nil
	case command == "shell id -u":
		return []byte("0"), nil
	case command == "forward --list":
		return nil, nil
	case strings.HasPrefix(command, "shell sh /data/local/tmp/baiz-frida-"):
		return []byte("BAIZ_FRIDA_RESTORED"), nil
	case strings.Contains(command, "sha256sum"):
		return []byte(r.sum + "  binary"), nil
	case strings.HasSuffix(command, "--version"):
		return []byte(r.version), nil
	case strings.HasPrefix(command, "shell mkdir"), strings.HasPrefix(command, "shell sh -c"), strings.HasPrefix(command, "push "), strings.HasPrefix(command, "shell chmod"), strings.HasPrefix(command, "forward --no-rebind"):
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected fixture command %s", command)
}

func TestFridaProtocolErrorInvalidatesReadyAndOwnedRecoveryWorks(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	runner := &fridaHealthRunner{sum: strings.Repeat("a", 64), version: "17.18.0"}
	di, err := NewDeviceIntegration(s, "fake-adb", "", device.Options{Runner: runner, Resolver: func(_, c string) (string, error) { return c, nil }})
	if err != nil {
		t.Fatal(err)
	}
	lab, err := di.manager.AcquireLab(context.Background(), p.DeviceSerial)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	dir := t.TempDir()
	client := filepath.Join(dir, "frida")
	// Three protocol failures exhaust the startup retry. The owned lease is
	// restored and reinstalled once; the fourth call succeeds.
	writeHostFixture(t, dir, "frida-ps", `#!/bin/sh
count_file='`+filepath.Join(dir, "count")+`'
n=0
if [ -f "$count_file" ]; then read n < "$count_file"; fi
n=$((n+1))
echo "$n" > "$count_file"
if [ "$n" -le 3 ]; then echo ProtocolError; exit 0; fi
echo ' PID  Name'
echo ' 123 fixture.app'
`, `@echo off
set n=0
if exist "%~dp0count" set /p n=<"%~dp0count"
set /a n+=1
>"%~dp0count" echo %n%
if %n% leq 3 (
echo ProtocolError
exit /b 0
)
echo  PID  Name
echo  123 fixture.app
`)
	d := &runtimeDevice{rt: rt, t: task, lab: lab, ctx: context.Background(), fridaArtifact: &runtimeFridaArtifact{Client: client, Version: runner.version, SHA256: runner.sum, Path: filepath.Join(dir, "server")}, state: DeviceCaptureState{Debugger: "ready", Hook: "ready"}}
	if err = d.prepareDebugger(); err != nil {
		t.Fatal(err)
	}
	state := d.status()
	if state.Debugger == "ready" || state.DebuggerCheckedAt == "" || state.DebugError != "" {
		t.Fatal("protocol check did not replace stale ready with attach pending", state)
	}
	commands := strings.Join(runner.calls, "\n")
	if strings.Count(commands, "shell mkdir") != 2 || !strings.Contains(commands, ".restore.sh") || strings.Contains(commands, "killall") {
		t.Fatal(commands)
	}
	writeHostFixture(t, dir, "frida-ps", "#!/bin/sh\necho ProtocolError\n", "@echo off\necho ProtocolError\n")
	if err = d.checkDebugger(context.Background()); err == nil {
		t.Fatal("ProtocolError with exit 0 accepted")
	}
	d.debuggerBlocked(err)
	if d.status().Debugger != "blocked" || d.status().Hook != "blocked" {
		t.Fatal(d.status())
	}
}

// frida-tools ends frida-ps with a "press Enter" prompt. At EOF its wait for
// cancellation exits 1 after the process table was already printed.
func TestFridaCheckAnswersClientExitPrompt(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	dir := t.TempDir()
	writeHostFixture(t, dir, "frida-ps", `#!/bin/sh
if read -r line; then echo ' PID  Name'; echo ' 123 fixture.app'; exit 0; fi
echo 'ValueError: file descriptor cannot be a negative integer (-42)' >&2
exit 1
`, `@echo off
echo  PID  Name
echo  123 fixture.app
exit /b 0
`)
	d := &runtimeDevice{rt: rt, t: task, ctx: context.Background(), fridaAddress: "127.0.0.1:1", fridaArtifact: &runtimeFridaArtifact{Client: filepath.Join(dir, "frida"), Version: "17.18.0", SHA256: strings.Repeat("a", 64), Path: filepath.Join(dir, "server")}, state: DeviceCaptureState{}}
	if err := d.checkDebugger(context.Background()); err != nil {
		t.Fatal("a client that listed processes was rejected at its exit prompt", err)
	}
}

func TestFridaDirectCommunicationFailureInvalidatesCapability(t *testing.T) {
	message := "Failed to attach: unable to communicate with remote frida-server; please ensure that major versions match"
	if !fridaCommandFailed("frida -H 127.0.0.1:30001 -p 42", message) {
		t.Fatal("exit-zero diagnostic was ignored")
	}
	if fridaCommandFailed("cat evidence/frida-jsb-inventory.out", message) {
		t.Fatal("historical log was treated as a live failure")
	}
	if fridaCommandFailed("frida -H 127.0.0.1:30001 -p 42", "BAIZ2_OBSERVE ready") {
		t.Fatal("successful attachment was rejected")
	}
}
