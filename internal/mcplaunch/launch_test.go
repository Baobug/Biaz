package mcplaunch

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestEnvironmentScopesCredentialsToOneMCP(t *testing.T) {
	base := []string{"PATH=/usr/bin:/bin", "HOME=/isolated", "SERVICE_TOKEN=previous", "BAIZ2_PROVIDER_TOKEN=provider-secret", "BAIZ2_INTEL_TOKEN=intel-secret", Prefix + `A={"SERVICE_TOKEN":"synthetic-A"}`, Prefix + `B={"SERVICE_TOKEN":"synthetic-B"}`}
	for _, id := range []string{"A", "B"} {
		env, err := Environment(Prefix+id, base)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(env, "SERVICE_TOKEN=synthetic-"+id) || !slices.Contains(env, "PATH=/usr/bin:/bin") || !slices.Contains(env, "HOME=/isolated") {
			t.Fatal("missing own environment", id)
		}
		for _, value := range env {
			if strings.HasPrefix(value, "BAIZ2_") || value == "SERVICE_TOKEN=previous" {
				t.Fatal("unrelated environment forwarded")
			}
		}
	}
}

func TestInvalidEnvelopeDoesNotDiscloseValue(t *testing.T) {
	for _, tt := range []struct{ key, raw string }{{"OTHER", "{}"}, {Prefix + "A", "secret-invalid-json"}, {Prefix + "A", `{"BAIZ2_PROVIDER_TOKEN":"secret-value"}`}, {Prefix + "A", `{"BAD=KEY":"secret-value"}`}} {
		_, err := Environment(tt.key, []string{tt.key + "=" + tt.raw})
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid environment accepted or disclosed")
		}
	}
}

func TestLauncherExecPreservesStdioAndArguments(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_LAUNCH_TARGET") == "1" {
		if os.Getenv("SERVICE_TOKEN") != "synthetic-A" || os.Getenv("BAIZ2_PROVIDER_TOKEN") != "" {
			os.Exit(3)
		}
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Printf("%s:%s", os.Args[len(os.Args)-1], strings.TrimSpace(line))
		os.Exit(0)
	}
	if os.Getenv("GO_WANT_MCP_LAUNCH_TEST") == "1" {
		os.Setenv("GO_WANT_MCP_LAUNCH_TARGET", "1")
		if err := Run([]string{Prefix + "A", os.Args[0], "-test.run=^TestLauncherExecPreservesStdioAndArguments$", "argument with spaces"}); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestLauncherExecPreservesStdioAndArguments$")
	cmd.Env = append(os.Environ(), "GO_WANT_MCP_LAUNCH_TEST=1", Prefix+`A={"SERVICE_TOKEN":"synthetic-A"}`, "BAIZ2_PROVIDER_TOKEN=provider-secret")
	cmd.Stdin = strings.NewReader("stdio request\n")
	result, err := cmd.CombinedOutput()
	if err != nil || string(result) != "argument with spaces:stdio request" {
		t.Fatalf("launcher stdio/argv failed: %q %v", result, err)
	}
}
