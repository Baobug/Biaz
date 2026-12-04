package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFirstJavaHomeValidatesExecutable(t *testing.T) {
	home := t.TempDir()
	if e := os.MkdirAll(filepath.Join(home, "bin"), 0700); e != nil {
		t.Fatal(e)
	}
	java := "java"
	if runtime.GOOS == "windows" {
		java += ".exe"
	}
	if e := os.WriteFile(filepath.Join(home, "bin", java), []byte("fake"), 0755); e != nil {
		t.Fatal(e)
	}
	if got := firstJavaHome([]string{"/nonexistent", home}); got != home {
		t.Fatalf("got %q, want %q", got, home)
	}
	if got := firstJavaHome([]string{"/nonexistent"}); got != "" {
		t.Fatalf("invalid candidate accepted: %q", got)
	}
	noExec := t.TempDir()
	os.MkdirAll(filepath.Join(noExec, "bin"), 0700)
	if runtime.GOOS != "windows" {
		os.WriteFile(filepath.Join(noExec, "bin", java), []byte("x"), 0644)
	}
	if got := firstJavaHome([]string{noExec}); got != "" {
		t.Fatalf("non-executable java accepted: %q", got)
	}
}

func TestDetectUV(t *testing.T) {
	dir := t.TempDir()
	uv := filepath.Join(dir, "uv")
	if runtime.GOOS == "windows" {
		uv += ".exe"
	}
	if e := os.WriteFile(uv, []byte("#!/bin/sh\n"), 0755); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", dir)
	if got := detectUV(); got != uv {
		t.Fatalf("uv not discovered: %q", got)
	}

}

func TestWithJAVAHome(t *testing.T) {
	javaHome := filepath.Join(t.TempDir(), "jdk")
	originalPath := filepath.Join(t.TempDir(), "bin")
	bin := filepath.Join(javaHome, "bin")
	out := withJAVAHome([]string{"PATH=" + originalPath, "LANG=C", "JAVA_HOME=invalid"}, javaHome)
	joined := strings.Join(out, "\n")
	if !strings.Contains(joined, "PATH="+bin+string(os.PathListSeparator)+originalPath) || !strings.Contains(joined, "JAVA_HOME="+javaHome) || strings.Contains(joined, "JAVA_HOME=invalid") {
		t.Fatalf("unexpected env: %v", out)
	}
	out = withJAVAHome([]string{"LANG=C"}, javaHome)
	joined = strings.Join(out, "\n")
	if !strings.Contains(joined, "PATH="+bin) || !strings.Contains(joined, "LANG=C") {
		t.Fatalf("PATH not created: %v", out)
	}
	if env := withJAVAHome([]string{"PATH=/usr/bin"}, ""); len(env) != 1 || env[0] != "PATH=/usr/bin" {
		t.Fatalf("empty JAVA_HOME changed env: %v", env)
	}
}

func TestJadxCLIRequiresJadxAndJavaOnly(t *testing.T) {
	tc := fakeToolchain()
	tc.UV = ""
	if !tc.JadxCLIReady() || tc.JadxCLIPath() != "/opt/test/jadx" {
		t.Fatal("CLI incorrectly depends on GUI/MCP/uv")
	}
	tc.JavaHome = ""
	if tc.JadxCLIReady() {
		t.Fatal("CLI ready without JDK")
	}
	tc = fakeToolchain()
	tc.Tools[0].Available = false
	if tc.JadxCLIReady() {
		t.Fatal("CLI ready without executable")
	}
}
