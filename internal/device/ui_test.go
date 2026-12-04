package device

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

type wireUIRunner struct {
	calls                     []string
	limit                     int
	fail, foreign, wrongNonce bool
	nonce                     string
}

func (f *wireUIRunner) RunOutput(ctx context.Context, binary string, limit int, args ...string) ([]byte, error) {
	f.limit = limit
	return f.Run(ctx, binary, args...)
}
func (f *wireUIRunner) Run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	cmd := strings.Join(args[2:], " ")
	f.calls = append(f.calls, cmd)
	switch {
	case cmd == "get-state":
		return []byte("device"), nil
	case cmd == "shell getprop ro.kernel.qemu":
		return []byte("1"), nil
	case cmd == "shell pm path com.baiz.capture":
		return []byte("package:/data/app/baiz/base.apk"), nil
	case strings.HasPrefix(cmd, "shell CLASSPATH="):
		var request UIRequest
		raw, err := base64.RawURLEncoding.DecodeString(args[len(args)-1])
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		f.nonce = request.Nonce
		if f.fail {
			return nil, context.Canceled
		}
		if f.wrongNonce {
			request.Nonce = strings.Repeat("0", 32)
		}
		raw, err = json.Marshal(map[string]any{"nonce": request.Nonce, "result": UIResult{OK: true, TargetPackage: request.Package}})
		return append([]byte("baiz_payload="), raw...), err
	case strings.HasPrefix(cmd, "shell pidof baiz-ui-"):
		return []byte("1234"), nil
	case cmd == "exec-out cat /proc/1234/cmdline":
		if f.foreign {
			return []byte("com.baiz.capture\x00"), nil
		}
		return []byte("baiz-ui-" + f.nonce + "\x00"), nil
	case cmd == "shell kill -TERM 1234":
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected command: %s", cmd)
}
func TestUnifiedUIIsBoundedAndCancellationOnlyKillsOwnedProcess(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		fail, foreign, wrong bool
	}{{"success", false, false, false}, {"cancel", true, false, false}, {"reused_pid", true, true, false}, {"forged_confirmation", false, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &wireUIRunner{fail: tc.fail, foreign: tc.foreign, wrongNonce: tc.wrong}
			registry := &memoryRegistry{devices: map[string]Device{"emulator-5554": {Serial: "emulator-5554"}}}
			m := NewManager(registry, Options{Runner: f, Resolver: func(string, string) (string, error) { return "fake-adb", nil }})
			defer m.Close()
			l, err := m.AcquireLab(context.Background(), "emulator-5554")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			directory := t.TempDir()
			_, err = l.UI(context.Background(), UIRequest{Package: "com.baiz.fixture", Action: "observe"}, directory)
			if (err != nil) != (tc.fail || tc.wrong) {
				t.Fatal(err)
			}
			killed := false
			for _, cmd := range f.calls {
				if strings.Contains(cmd, "force-stop") || strings.Contains(cmd, "instrument") || strings.Contains(cmd, "mkdir") || strings.Contains(cmd, "com.baiz.ui/") {
					t.Fatal("unsafe/separate companion command", cmd)
				}
				if cmd == "shell kill -TERM 1234" {
					killed = true
				}
			}
			if killed == tc.foreign {
				t.Fatal("did not check the operation process owner", f.calls)
			}
			if f.limit != 16<<20 {
				t.Fatal("UI response has no screenshot budget", f.limit)
			}
			files, _ := os.ReadDir(directory)
			if err != nil && len(files) != 0 {
				t.Fatal("unconfirmed result saved")
			}
		})
	}
}
