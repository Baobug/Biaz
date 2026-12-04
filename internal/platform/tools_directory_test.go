package platform

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestToolsDirectoryStatusFollowsDataRootNotTaskOutputDirectory(t *testing.T) {
	s := testStore(t)
	want := filepath.Join(s.Root, "tools")
	status, err := RuntimeDefaultsStatus(s, Toolchain{})
	if err != nil || status.ToolsDirectory != want || status.ToolsDirectoryAvailable || status.ToolsDirectoryError == "" {
		t.Fatal(status, err)
	}
	if _, err = s.SetWorkDirectory(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(want, 0700); err != nil {
		t.Fatal(err)
	}
	status, err = RuntimeDefaultsStatus(s, Toolchain{})
	if err != nil || status.ToolsDirectory != want || !status.ToolsDirectoryAvailable || status.ToolsDirectoryError != "" {
		t.Fatal("task output setting changed tool directory", status, err)
	}
}

func TestOpenToolsDirectoryUsesOnlyFixedExistingFolder(t *testing.T) {
	s := testStore(t)
	want := filepath.Join(s.Root, "tools")
	opened := ""
	mux := http.NewServeMux()
	s.registerToolsDirectory(mux, func(_ context.Context, path string) error { opened = path; return nil })
	url := "/api/runtime/tools-directory/open"
	if response := call(mux, "POST", url, `{}`); response.Code != 409 || opened != "" {
		t.Fatal(response.Code, response.Body.String())
	}
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Fatal("opening should not create a tool installation")
	}
	if err := os.MkdirAll(want, 0700); err != nil {
		t.Fatal(err)
	}
	if response := call(mux, "POST", url, `{}`); response.Code != 200 || opened != want {
		t.Fatal(response.Code, response.Body.String(), opened)
	}
	opened = ""
	if response := call(mux, "POST", url, `{"path":"/tmp/unrelated"}`); response.Code != 400 || opened != "" {
		t.Fatal("caller-controlled directory admitted", response.Code)
	}
}

func TestToolsDirectoryRejectsFileAndSymlink(t *testing.T) {
	for _, link := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "symlink"}[link], func(t *testing.T) {
			s := testStore(t)
			path := filepath.Join(s.Root, "tools")
			if link {
				if err := os.Symlink(t.TempDir(), path); err != nil {
					t.Skip("symlinks unavailable", err)
				}
			} else if err := os.WriteFile(path, []byte("not a directory"), 0600); err != nil {
				t.Fatal(err)
			}
			opened := false
			mux := http.NewServeMux()
			s.registerToolsDirectory(mux, func(context.Context, string) error { opened = true; return nil })
			if response := call(mux, "POST", "/api/runtime/tools-directory/open", `{}`); response.Code != 409 || opened {
				t.Fatal("unexpected location opened", response.Code)
			}
		})
	}
}
