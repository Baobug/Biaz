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

// Opt-in: installs the bundled helper and operates its own status screen.
// Use only on a disposable emulator; it never opens a business application.
func TestDisposableEmulatorCompanionUI(t *testing.T) {
	serial := os.Getenv("BAIZ_DISPOSABLE_EMULATOR_SERIAL")
	if serial == "" {
		t.Skip("set BAIZ_DISPOSABLE_EMULATOR_SERIAL to a disposable emulator")
	}
	if !strings.HasPrefix(serial, "emulator-") {
		t.Fatal("only disposable local emulators are allowed")
	}
	registry := &memoryRegistry{devices: map[string]Device{serial: {Serial: serial}}}
	manager := NewManager(registry, Options{})
	defer manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	evidenceDir := t.TempDir()
	if parent := os.Getenv("BAIZ_EMULATOR_TEST_EVIDENCE_DIR"); parent != "" {
		if err := os.MkdirAll(parent, 0700); err != nil {
			t.Fatal(err)
		}
		var err error
		evidenceDir, err = os.MkdirTemp(parent, "emulator-ui-")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("helper-only evidence: %s", evidenceDir)
	}
	newEvidenceDir := func() string {
		t.Helper()
		dir, err := os.MkdirTemp(evidenceDir, "observation-")
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	lab, err := manager.AcquireLab(ctx, serial)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	if !lab.Emulator {
		t.Fatal("device did not attest emulator property")
	}
	bundle := filepath.Join("..", "companion", "baiz-device.apk")
	raw, err := os.ReadFile(filepath.Join("..", "companion", "bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		SHA256 string `json:"sha256"`
	}
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if err = lab.EnsureCompanion(ctx, bundle, manifest.SHA256); err != nil {
		t.Fatal(err)
	}
	if out, err := lab.Command(ctx, "shell", "am", "start", "-n", "com.baiz.capture/.StatusActivity"); err != nil {
		t.Fatalf("start helper: %v %s", err, out)
	}
	result, err := lab.UI(ctx, UIRequest{Package: CompanionPackage, Action: "observe", Screenshot: true, IncludeImage: true}, newEvidenceDir())
	if err != nil || !result.OK || result.Screenshot == "" || len(result.Nodes) == 0 {
		t.Fatalf("helper observation failed: %+v %v", result, err)
	}
	// A freshly opened Android activity can still be in its window transition.
	// Require two successive identical observations before testing stale guards.
	var repeated UIResult
	settled := false
	previousFingerprint := result.Fingerprint
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		repeated, err = lab.UI(ctx, UIRequest{Package: CompanionPackage, Action: "observe"}, newEvidenceDir())
		if err != nil || !repeated.OK {
			t.Fatalf("helper re-observation failed: %+v %v", repeated, err)
		}
		if repeated.Fingerprint == result.Fingerprint {
			settled = true
			break
		}
		previousFingerprint = result.Fingerprint
		result = repeated
	}
	if !settled {
		t.Fatalf("helper screen did not settle: %q -> %q", previousFingerprint, repeated.Fingerprint)
	}
	x, y := 500, 500
	coordinateTap, err := lab.UI(ctx, UIRequest{Package: CompanionPackage, Action: "tap", SnapshotFingerprint: repeated.Fingerprint, X: &x, Y: &y}, newEvidenceDir())
	if err != nil || !coordinateTap.OK || !coordinateTap.ActionDelivered {
		t.Fatalf("helper coordinate tap failed: %+v %v", coordinateTap, err)
	}
	var target *UINode
	for i := range result.Nodes {
		if strings.Contains(result.Nodes[i].Text, "Baiz 设备助手") && result.Nodes[i].Enabled {
			target = &result.Nodes[i]
			break
		}
	}
	if target == nil {
		t.Fatal("helper status label was not observed")
	}
	tap, err := lab.UI(ctx, UIRequest{Package: CompanionPackage, Action: "tap", NodePath: target.Path, NodeFingerprint: target.Fingerprint}, newEvidenceDir())
	if err != nil || !tap.OK || !tap.ActionDelivered {
		t.Fatalf("helper tap failed: %+v %v", tap, err)
	}
}
