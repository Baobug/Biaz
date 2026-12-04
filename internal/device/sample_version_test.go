package device

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type sampleVersionRunner struct {
	calls     [][]string
	hash      string
	installed bool
	split     bool
	fail      bool
	mismatch  bool
}

func (r *sampleVersionRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, append([]string(nil), args...))
	command := strings.Join(args[2:], " ")
	switch {
	case command == "shell pm path com.baiz.test":
		if r.split && !r.installed {
			return []byte("package:/data/app/test/base.apk\npackage:/data/app/test/split.apk\n"), nil
		}
		return []byte("package:/data/app/test/base.apk\n"), nil
	case strings.HasPrefix(command, "shell sha256sum "):
		if r.installed && !r.mismatch {
			return []byte(r.hash + " base.apk"), nil
		}
		return []byte(strings.Repeat("0", 64) + " base.apk"), nil
	case len(args) > 2 && args[2] == "install":
		if r.fail {
			return []byte("Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE]"), fmt.Errorf("install failed")
		}
		r.installed = true
		return []byte("Success"), nil
	}
	return nil, fmt.Errorf("unexpected command %v", args)
}

func TestInstalledAppUsesSelectedSampleWithoutUninstalling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.apk")
	file, _ := os.Create(path)
	z := zip.NewWriter(file)
	entry, _ := z.Create("AndroidManifest.xml")
	_, _ = entry.Write(binaryManifest())
	_ = z.Close()
	_ = file.Close()
	raw, _ := os.ReadFile(path)
	sum := sha256.Sum256(raw)
	for _, scenario := range []struct {
		name                  string
		split, fail, mismatch bool
	}{{name: "replace older or newer"}, {name: "replace split installation", split: true}, {name: "preserve data on signature mismatch", fail: true}, {name: "verify replacement", mismatch: true}} {
		t.Run(scenario.name, func(t *testing.T) {
			r := &sampleVersionRunner{hash: hex.EncodeToString(sum[:]), split: scenario.split, fail: scenario.fail, mismatch: scenario.mismatch}
			manager := NewManager(&memoryRegistry{}, Options{Runner: r})
			defer manager.Close()
			lab := &Lab{manager: manager, binary: "fake-adb", Serial: "emulator-test"}
			pkg, err := lab.EnsureAPKWithInstall(context.Background(), path, false)
			if (err != nil) != (scenario.fail || scenario.mismatch) {
				t.Fatal(pkg, err)
			}
			if !scenario.fail && !scenario.mismatch && pkg != "com.baiz.test" {
				t.Fatal(pkg)
			}
			installed := false
			for _, args := range r.calls {
				if slices.Contains(args, "uninstall") || slices.Contains(args, "clear") {
					t.Fatal("destructive replacement", args)
				}
				if len(args) > 2 && args[2] == "install" {
					installed = true
					if !slices.Contains(args, "-r") || !slices.Contains(args, "-d") {
						t.Fatal("not an in-place replacement", args)
					}
				}
			}
			if !installed {
				t.Fatal("different sample was not installed")
			}
		})
	}
	r := &sampleVersionRunner{hash: hex.EncodeToString(sum[:]), installed: true}
	manager := NewManager(&memoryRegistry{}, Options{Runner: r})
	defer manager.Close()
	lab := &Lab{manager: manager, binary: "fake-adb", Serial: "emulator-test"}
	if _, err := lab.EnsureSampleAPK(context.Background(), path, r.hash, false); err != nil {
		t.Fatal("identical sample was not reused", err)
	}
	for _, args := range r.calls {
		if slices.Contains(args, "install") {
			t.Fatal("identical sample reinstalled")
		}
	}
	r.calls = nil
	if _, err := lab.EnsureSampleAPK(context.Background(), path, strings.Repeat("f", 64), true); err == nil {
		t.Fatal("tampered sample installed")
	}
	if len(r.calls) != 0 {
		t.Fatal("device touched before sample integrity check")
	}
}
