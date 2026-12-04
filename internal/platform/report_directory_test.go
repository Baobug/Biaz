package platform

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenResultDirectoryUsesOnlyManagedTaskPath(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	root, err := s.taskDirectory(task)
	if err != nil {
		t.Fatal(err)
	}
	want, err := workspaceDir(root, "result")
	if err != nil {
		t.Fatal(err)
	}
	opened := ""
	mux := http.NewServeMux()
	s.registerResultDirectory(mux, func(_ context.Context, path string) error { opened = path; return nil })
	url := "/api/tasks/" + task.ID + "/result/open"
	if w := call(mux, "POST", url, `{}`); w.Code != 200 || opened != want {
		t.Fatal(w.Code, w.Body.String(), opened)
	}
	opened = ""
	if w := call(mux, "POST", url, `{"path":"/tmp/unrelated"}`); w.Code != 400 || opened != "" {
		t.Fatal("caller path accepted", w.Code)
	}
	if w := call(mux, "POST", "/api/tasks/task_missing/result/open", `{}`); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestOpenResultDirectoryRejectsMissingAndSymlinkDestinations(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	root, _ := s.taskDirectory(task)
	mux := http.NewServeMux()
	called := false
	s.registerResultDirectory(mux, func(context.Context, string) error { called = true; return nil })
	url := "/api/tasks/" + task.ID + "/result/open"
	if w := call(mux, "POST", url, `{}`); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "result")); err != nil {
		t.Fatal(err)
	}
	if w := call(mux, "POST", url, `{}`); w.Code != 409 || called {
		t.Fatal("symlink target opened", w.Code)
	}
}
