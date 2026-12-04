package device

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestDeviceExecRunnerHelper(t *testing.T) {
	if os.Getenv("BAIZ_TEST_DEVICE_EXEC_HELPER") != "1" {
		return
	}
	fmt.Fprint(os.Stdout, "baiz_payload={\"ok\":true}\n")
	fmt.Fprint(os.Stderr, "adb diagnostic noise\n")
	if os.Getenv("BAIZ_TEST_DEVICE_EXEC_FAIL") == "1" {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestDeviceExecRunnerKeepsSuccessfulPayloadSeparateFromStderr(t *testing.T) {
	t.Setenv("BAIZ_TEST_DEVICE_EXEC_HELPER", "1")
	out, err := (ExecRunner{}).RunOutput(context.Background(), os.Args[0], 4096, "-test.run=^TestDeviceExecRunnerHelper$")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "baiz_payload=") || strings.Contains(string(out), "adb diagnostic noise") {
		t.Fatalf("stderr corrupted ADB payload: %q", out)
	}
}

func TestDeviceExecRunnerReturnsDiagnosticsOnFailure(t *testing.T) {
	t.Setenv("BAIZ_TEST_DEVICE_EXEC_HELPER", "1")
	t.Setenv("BAIZ_TEST_DEVICE_EXEC_FAIL", "1")
	out, err := (ExecRunner{}).RunOutput(context.Background(), os.Args[0], 4096, "-test.run=^TestDeviceExecRunnerHelper$")
	if err == nil || !strings.Contains(string(out), "adb diagnostic noise") {
		t.Fatalf("failure lost diagnostic: %q, %v", out, err)
	}
}
