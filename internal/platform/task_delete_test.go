package platform

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDeleteTaskRemovesOwnedFilesAndRecordsButKeepsSharedMaterial(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	other := testTask(t, s, p, "backend")
	dir, _ := s.taskDirectory(task)
	otherDir, _ := s.taskDirectory(other)
	if err := workspaceWrite(dir, "source/code.txt", []byte("task-source")); err != nil {
		t.Fatal(err)
	}
	if err := workspaceWrite(otherDir, "keep.txt", []byte("other-task")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "external-link")); err != nil {
		t.Fatal(err)
	}
	guardDir, err := workspaceDir(s.Root, filepath.Join("guard", p.ID, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(guardDir, "audit.jsonl"), []byte("synthetic audit"), 0600); err != nil {
		t.Fatal(err)
	}
	intel, err := s.CreateIntel(p.ID, task.ID, "note", "task intelligence", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	sample := managedSample(t, s)
	if err = s.recordTokenUsage(task.ID, "thread", TokenUsage{Input: 100, Output: 20, Total: 120}, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		if err := save(tx, "knowledge", "shared-knowledge", Knowledge{ID: "shared-knowledge", TaskID: task.ID, ProjectID: p.ID, Title: "已沉淀知识", Content: "shared"}); err != nil {
			return err
		}
		if err := save(tx, "runtime_run", "run-delete", RuntimeRun{ID: "run-delete", TaskID: task.ID, ProjectID: p.ID, Status: "completed"}); err != nil {
			return err
		}
		return save(tx, moduleQueueKind, "q-delete", QueueEntry{ID: "q-delete", TaskID: task.ID, ProjectID: p.ID, Status: "paused"})
	}); err != nil {
		t.Fatal(err)
	}
	w := call(testHandler(t, s), "DELETE", "/api/tasks/"+task.ID, "{}")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if _, err = s.Task(task.ID); err != errNotFound {
		t.Fatal("task remains", err)
	}
	for _, path := range []string{dir, guardDir} {
		if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("task files remain", path, err)
		}
	}
	for _, path := range []string{filepath.Join(otherDir, "keep.txt"), filepath.Join(outside, "keep.txt"), filepath.Join(s.Root, "samples", sample.ID+".blob")} {
		if _, err = os.Stat(path); err != nil {
			t.Fatal("unrelated file removed", path, err)
		}
	}
	var count int
	for _, query := range []string{"SELECT count(*) FROM records WHERE kind='runtime_run' AND id='run-delete'", "SELECT count(*) FROM records WHERE kind='module_queue' AND id='q-delete'", "SELECT count(*) FROM intelligence WHERE id='" + intel.ID + "'", "SELECT count(*) FROM task_file_exports WHERE task_id='" + task.ID + "'"} {
		if err = s.db.QueryRow(query).Scan(&count); err != nil || count != 0 {
			t.Fatal(query, count, err)
		}
	}
	if err = s.db.QueryRow("SELECT count(*) FROM records WHERE kind='knowledge' AND id='shared-knowledge'").Scan(&count); err != nil || count != 1 {
		t.Fatal("shared knowledge lost")
	}
	usage, err := s.totalTokenUsage()
	if err != nil || usage.Total != 120 {
		t.Fatal("historical usage lost", usage, err)
	}
	if w = call(testHandler(t, s), "DELETE", "/api/tasks/"+task.ID, "{}"); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestDeleteTaskRejectsActiveWorkerReplayAndSymlinkParents(t *testing.T) {
	for _, condition := range []string{"running", "queued", "worker", "replay", "symlink"} {
		t.Run(condition, func(t *testing.T) {
			s := testStore(t)
			task := testTask(t, s, testProject(t, s), "backend")
			dir, _ := s.taskDirectory(task)
			switch condition {
			case "running", "queued":
				mutateTask(t, s, task.ID, func(task *Task) { task.Status = condition })
			case "worker":
				s.runtimeActive = map[string]runtimeReservation{"q:stamp": {TaskID: task.ID}}
				if err := s.transaction(func(tx *sql.Tx) error {
					return save(tx, moduleQueueKind, "q", QueueEntry{ID: "q", TaskID: task.ID, ProjectID: task.ProjectID, Status: "paused", CreatedAt: "stamp"})
				}); err != nil {
					t.Fatal(err)
				}
			case "replay":
				s.replayActive = map[string]bool{task.ID: true}
			case "symlink":
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), dir); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.DeleteTask(task.ID); err == nil {
				t.Fatal("unsafe deletion accepted")
			}
			if _, err := s.Task(task.ID); err != nil {
				t.Fatal("refused deletion removed task")
			}
			if _, err := os.Lstat(dir); err != nil {
				t.Fatal("refused deletion removed files", err)
			}
		})
	}
}

func TestInterruptedTaskDeletionContinuesAtStartupAndCannotResume(t *testing.T) {
	s := testStore(t)
	task := testTask(t, s, testProject(t, s), "backend")
	var job taskDeletion
	if err := s.transaction(func(tx *sql.Tx) error {
		paths, err := s.taskDeletionPaths(tx, task, "recovery")
		if err != nil {
			return err
		}
		job = taskDeletion{ID: "task-delete:" + task.ID, TaskID: task.ID, ProjectID: task.ProjectID, Paths: paths}
		task.Status = "deleting"
		if err = save(tx, "task", task.ID, task); err != nil {
			return err
		}
		return save(tx, "task_deletion", job.ID, job)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Action(task.ID, "resume"); err == nil {
		t.Fatal("deleting task resumed")
	}
	if err := s.EnqueueModule(task.ID, "backend", ""); err == nil {
		t.Fatal("deleting task requeued")
	}
	handle, err := openDeletionDir(job.Paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = handle.parent.Rename(handle.name, handle.trash); err != nil {
		t.Fatal(err)
	}
	handle.parent.Close()
	root := s.Root
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err = reopened.Task(task.ID); err != errNotFound {
		t.Fatal("interrupted deletion not recovered", err)
	}
	if _, err = os.Stat(filepath.Join(job.Paths[0].Root, filepath.Dir(job.Paths[0].Relative), job.Paths[0].Trash)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staged task files remain", err)
	}
}
