package host

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Batch scripts such as sdkmanager.bat inspect their own arguments with
// %~1/%~2. Simple tokens must arrive without quote or caret remnants.
func TestWindowsBatchArgumentsForScriptInspection(t *testing.T) {
	script := filepath.Join(t.TempDir(), "echoargs.bat")
	body := "@echo off\r\necho one=[%~1]\r\necho two=[%~2]\r\necho three=[%~3]\r\n"
	if err := os.WriteFile(script, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script, `--sdk_root=C:\Users\Name\tools`, "build-tools;34.0.0", "a b")
	if err := prepareCommand(cmd); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, want := range []string{`one=[--sdk_root=C:\Users\Name\tools]`, `two=[build-tools;34.0.0]`, `three=[a b]`} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("output %q does not contain %q", out, want)
		}
	}
}
