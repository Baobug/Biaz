package platform

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeleteWaitsForBackgroundExit(t *testing.T) {
	store := testStore(t)
	task := testTask(t, store, testProject(t, store), "backend")
	dir, err := store.taskDirectory(task)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "keep.txt")
	if err = os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	worker, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := &RuntimeIntegration{unpackJobs: map[string]unpackJob{task.ID: {cancel: cancel, done: done}}}
	store.prepareTaskDelete = func(ctx context.Context, id string) error {
		wait, stop := context.WithCancel(ctx)
		stop()
		return rt.stopUnpack(wait, id)
	}
	if err = store.DeleteTask(task.ID); err == nil || !strings.Contains(err.Error(), "后台作业仍在清理") || worker.Err() == nil {
		t.Fatal("expected cancelled worker and refused delete", err)
	}
	current, err := store.Task(task.ID)
	if err != nil || current.Status != task.Status {
		t.Fatal(current.Status, err)
	}
	if _, err = os.Stat(file); err != nil {
		t.Fatal(err)
	}
	close(done)
	store.prepareTaskDelete = rt.stopUnpack
	if err = store.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}
}

func TestReportStagesExcludeBackgroundJob(t *testing.T) {
	store, task := packedDraft(t)
	if _, err := store.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt := &RuntimeIntegration{store: store}
	for _, stage := range []string{"preparing", "writing", "exporting"} {
		mutateTask(t, store, task.ID, func(current *Task) { current.ReportGeneration = &ReportGeneration{Status: stage} })
		if _, err := rt.requestUnpack(task.ID, "existing", ""); err == nil || !strings.Contains(err.Error(), "报告正在生成") {
			t.Fatalf("stage=%s err=%v", stage, err)
		}
	}
}
