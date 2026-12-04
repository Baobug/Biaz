package device

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in real-device test. It only opens the Baiz helper's own screen; it
// neither uninstalls an existing helper nor opens a business application.
func TestPhysicalCompanionUI(t *testing.T) {
	serial := os.Getenv("BAIZ_PHYSICAL_TEST_SERIAL")
	if serial == "" {
		t.Skip("set BAIZ_PHYSICAL_TEST_SERIAL to an authorized physical test device")
	}
	if strings.HasPrefix(serial, "emulator-") {
		t.Fatal("the physical-device test does not accept an emulator")
	}
	registry := &memoryRegistry{devices: map[string]Device{serial: {Serial: serial}}}
	manager := NewManager(registry, Options{})
	defer manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	lab, err := manager.AcquireLab(ctx, serial)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	if lab.Emulator {
		t.Fatal("device reports itself as an emulator")
	}
	if !lab.RootAvailable(ctx) {
		t.Fatal("root access was not available on the test device")
	}
	raw, err := os.ReadFile(filepath.Join("..", "companion", "bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if err := lab.EnsureCompanion(ctx, filepath.Join("..", "companion", "baiz-device.apk"), manifest.SHA256); err != nil {
		t.Fatal(err)
	}
	if out, err := lab.Command(ctx, "shell", "am", "start", "-n", "com.baiz.capture/.StatusActivity"); err != nil {
		t.Fatalf("open helper screen: %v %s", err, out)
	}
	dir := t.TempDir()
	if parent := os.Getenv("BAIZ_PHYSICAL_TEST_EVIDENCE_DIR"); parent != "" {
		if err := os.MkdirAll(parent, 0700); err != nil {
			t.Fatal(err)
		}
		dir, err = os.MkdirTemp(parent, "physical-ui-")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("helper-only evidence: %s", dir)
	}
	observe := filepath.Join(dir, "observe")
	if err := os.Mkdir(observe, 0700); err != nil {
		t.Fatal(err)
	}
	first, err := lab.UI(ctx, UIRequest{Package: CompanionPackage, Action: "observe", Screenshot: true, IncludeImage: true}, observe)
	if err != nil || !first.OK || first.Screenshot == "" || len(first.Nodes) == 0 {
		t.Fatalf("helper observation failed: %+v %v", first, err)
	}
	var target *UINode
	for i := range first.Nodes {
		if strings.Contains(first.Nodes[i].Text, "Baiz 设备助手") && first.Nodes[i].Enabled {
			target = &first.Nodes[i]
			break
		}
	}
	if target == nil {
		t.Fatal("helper status label was not observed")
	}
	tapDir := filepath.Join(dir, "tap")
	if err := os.Mkdir(tapDir, 0700); err != nil {
		t.Fatal(err)
	}
	tap, err := lab.UI(ctx, UIRequest{Package: CompanionPackage, Action: "tap", SnapshotFingerprint: first.Fingerprint, NodePath: target.Path, NodeFingerprint: target.Fingerprint}, tapDir)
	if err != nil || !tap.OK || !tap.ActionDelivered {
		t.Fatalf("helper tap failed: %+v %v", tap, err)
	}
}
