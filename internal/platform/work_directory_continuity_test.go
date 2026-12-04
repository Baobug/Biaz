package platform

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkDirectoryChangeKeepsExistingSamplesTasksAndKnowledgeUsable(t *testing.T) {
	data := t.TempDir()
	s, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	oldProject := testProject(t, s)
	oldTask := runtimeTask(t, s, oldProject)
	oldSample := managedSample(t, s)
	oldPath, err := s.sampleFile(oldSample)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ImportKnowledge([]Knowledge{{Title: "切换目录后仍可读取的方法", Category: "测试", Topic: "目录", Content: "synthetic knowledge"}})
	if err != nil {
		t.Fatal(err)
	}
	newRoot := filepath.Join(t.TempDir(), "新工作目录 with spaces")
	configured, err := s.SetWorkDirectory(newRoot)
	if err != nil {
		t.Fatal(err)
	}
	newRoot = configured.Path
	newProject := testProject(t, s)
	newTask := runtimeTask(t, s, newProject)
	if !strings.HasPrefix(newTask.WorkDirectory, newRoot+string(filepath.Separator)) {
		t.Fatal("new task did not use new directory", newTask.WorkDirectory)
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		current, e := get[Task](tx, "task", oldTask.ID)
		if e != nil {
			return e
		}
		if current.WorkDirectory != oldTask.WorkDirectory {
			t.Fatal("old task was redirected")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(oldPath); err != nil {
		t.Fatal("old sample lost", err)
	}
	rt := NewRuntimeIntegration(s)
	spec, _, err := rt.prepare(newTask, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Workspace != newTask.WorkDirectory {
		t.Fatal("runtime used stale directory", spec.Workspace)
	}
	guide, err := os.ReadFile(filepath.Join(spec.Workspace, "knowledge", "README.md"))
	if err != nil || !strings.Contains(string(guide), "切换目录后仍可读取的方法") {
		t.Fatal("global knowledge unavailable", err)
	}
	rt.Close()
	s.Close()
	s, err = Open(data)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	settings, err := s.WorkDirectorySettings()
	if err != nil || settings.Path != newRoot {
		t.Fatal(settings, err)
	}
	if _, err = s.samplePath(oldSample.ID); err != nil {
		t.Fatal("old sample inaccessible after restart", err)
	}
}
