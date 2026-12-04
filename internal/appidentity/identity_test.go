package appidentity

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnvironmentAliasesAndSessionContinuity(t *testing.T) {
	t.Setenv("BAIZ2_ADDR", "legacy")
	t.Setenv("BAIZ_ADDR", "")
	if Env("BAIZ_ADDR") != "legacy" {
		t.Fatal("lost legacy configuration")
	}
	t.Setenv("BAIZ_ADDR", "current")
	if Env("BAIZ2_ADDR") != "current" {
		t.Fatal("new configuration did not take precedence")
	}
	root := t.TempDir()
	if AgentDirectory(root) != ".baiz-agent" {
		t.Fatal("wrong new session directory")
	}
	legacy := filepath.Join(root, ".baiz2-agent")
	if err := os.Mkdir(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if AgentHome(root) != legacy {
		t.Fatal("historical sessions lost")
	}
}
