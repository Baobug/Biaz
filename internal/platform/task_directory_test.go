package platform

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenTaskDirectoryUsesTaskBindingAndRejectsCallerPath(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	root, err := s.taskDirectory(task)
	if err != nil {
		t.Fatal(err)
	}
	opened := ""
	mux := http.NewServeMux()
	s.registerTaskDirectory(mux, func(_ context.Context, path string) error { opened = path; return nil })
	url := "/api/tasks/" + task.ID + "/directory/open"
	if w := call(mux, "POST", url, `{}`); w.Code != 200 || opened != root {
		t.Fatal(w.Code, w.Body.String(), opened)
	}
	opened = ""
	if w := call(mux, "POST", url, `{"path":"/tmp/other"}`); w.Code != 400 || opened != "" {
		t.Fatal("client-controlled directory accepted", w.Code, opened)
	}
	if w := call(mux, "GET", url, ""); w.Code != 405 {
		t.Fatal("GET opened folder", w.Code)
	}
	if w := call(mux, "POST", "/api/tasks/task_missing/directory/open", `{}`); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestOpenTaskDirectoryRejectsUnavailableOrEscapedDirectories(t *testing.T) {
	for _, mode := range []string{"missing", "symlink", "file", "deleting"} {
		t.Run(mode, func(t *testing.T) {
			s := testStore(t)
			task := runtimeTask(t, s, testProject(t, s))
			root, _ := s.taskDirectory(task)
			if mode == "deleting" {
				mutateTask(t, s, task.ID, func(task *Task) { task.Status = "deleting" })
			} else {
				if err := os.RemoveAll(root); err != nil {
					t.Fatal(err)
				}
				if mode == "symlink" {
					if err := os.Symlink(t.TempDir(), root); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "file" {
					if err := os.WriteFile(root, []byte("not a directory"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			called := false
			mux := http.NewServeMux()
			s.registerTaskDirectory(mux, func(context.Context, string) error { called = true; return nil })
			w := call(mux, "POST", "/api/tasks/"+task.ID+"/directory/open", `{}`)
			if w.Code != 409 || called {
				t.Fatal(mode, w.Code, w.Body.String(), called)
			}
		})
	}
}

func TestOpenTaskDirectoryUsesOriginalStorageRootAndReportsOpenerFailure(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	root, _ := s.taskDirectory(task)
	// A later global setting must not redirect the already-bound task.
	if _, err := s.SetWorkDirectory(filepath.Join(t.TempDir(), "new-work")); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.registerTaskDirectory(mux, func(_ context.Context, path string) error {
		if path != root {
			t.Error("wrong bound path", path)
		}
		return errors.New("synthetic opener failure")
	})
	if w := call(mux, "POST", "/api/tasks/"+task.ID+"/directory/open", `{}`); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
}
