//go:build darwin || linux

package platform

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"baiz/internal/host"
)

func TestToolWrapperPOSIXSpecialPaths(t *testing.T) {
	previous := ManagedToolsRoot()
	t.Cleanup(func() { SetManagedToolsRoot(previous) })
	for _, directory := range []struct{ name, value string }{
		{"spaces_unicode", "中文 目录"},
		{"environment", "$HOME ${HOME}"},
		{"substitution", "$(touch PATH_EXPANDED)"},
		{"backticks", "`touch PATH_EXPANDED`"},
		{"quotes", "single' and \"double\""},
		{"backslash", `back\slash`},
	} {
		t.Run(directory.name, func(t *testing.T) {
			working := t.TempDir()
			root := filepath.Join(working, directory.value)
			SetManagedToolsRoot(root)
			bin := filepath.Join(root, "helpers")
			if err := os.MkdirAll(bin, 0700); err != nil {
				t.Fatal(err)
			}
			// A real shell executable reports its argv without evaluating it.
			for _, name := range []string{"tool", "java"} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nprintf '%s\\000' \"$@\"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			java, jar := filepath.Join(bin, "java"), filepath.Join(root, "file '$HOME.jar")
			script := filepath.Join(root, "file '$HOME.py")
			arguments := []string{"a b", "", "$HOME", "$(touch ARG_EXPANDED)", "quote'\"", `back\slash`}
			for _, wrapper := range []struct {
				name   string
				spec   toolWrapper
				prefix []string
			}{
				{"direct", toolWrapper{Direct: filepath.Join(bin, "tool")}, nil},
				{"java", toolWrapper{Java: java, JavaJar: jar}, []string{"-jar", jar}},
				{"java_path", toolWrapper{JavaJar: jar}, []string{"-jar", jar}},
				{"interpreter", toolWrapper{Interpreter: filepath.Join(bin, "tool"), Script: script}, []string{script}},
			} {
				t.Run(wrapper.name, func(t *testing.T) {
					if err := writeToolWrapper(wrapper.name, wrapper.spec); err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, filepath.Join(managedToolBin(), wrapper.name), arguments...)
					cmd.Dir = working
					out, err := host.CombinedOutput(cmd)
					if err != nil {
						t.Fatalf("wrapper failed: %v: %s", err, out)
					}
					want := strings.Join(append(wrapper.prefix, arguments...), "\x00") + "\x00"
					if string(out) != want {
						t.Fatalf("arguments changed: got %q, want %q", out, want)
					}
					for _, marker := range []string{"PATH_EXPANDED", "ARG_EXPANDED"} {
						if _, err := os.Stat(filepath.Join(working, marker)); !os.IsNotExist(err) {
							t.Fatalf("shell expanded a literal: %s (%v)", marker, err)
						}
					}
				})
			}
		})
	}
}
