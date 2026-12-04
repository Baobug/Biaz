package platform

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"baiz/internal/agent"
	"baiz/internal/agent/contract"
	"baiz/internal/storage"
)

func TestSnapshotReportLeavesLiveDatabaseAndWorkspaceExportsUntouched(t *testing.T) {
	rt, task, root := reportFixture(t)
	// The normal Store still holds the real writer lock throughout the export.
	var before []byte
	if err := rt.store.db.QueryRow("SELECT body FROM records WHERE kind='task' AND id=?", task.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "task.json")
	sentinel := []byte("live host owns this task export")
	if err := os.WriteFile(path, sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	out, err := exportTaskReportSnapshot(context.Background(), rt.store.Root, task.ID, func(worker *RuntimeIntegration) {
		worker.reporterRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
			calls++
			return validReportOutput(), nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !out.Detached || out.Generation.Status != "completed" || len(out.Files) != 2 {
		t.Fatal(out)
	}
	for _, f := range out.Files {
		if _, err := os.Stat(filepath.Join(root, f.Path)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(out.Manifest); err != nil {
		t.Fatal(err)
	}
	var after []byte
	if err := rt.store.db.QueryRow("SELECT body FROM records WHERE kind='task' AND id=?", task.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("snapshot worker changed live task")
	}
	actual, _ := os.ReadFile(path)
	if !bytes.Equal(actual, sentinel) {
		t.Fatal("snapshot exporter overwrote live task.json")
	}
}

func TestSnapshotReprintUsesOnlyCompletedOwnReportSession(t *testing.T) {
	rt, task, _ := reportFixture(t)
	ledger, err := storage.Open(filepath.Join(rt.store.Root, "agent.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	state := contract.State{ID: "session_report_fixture", TaskID: task.ID, RoleID: reportWriterAgentID, Phase: "completed", Messages: []contract.Message{{Role: "assistant", Text: "以下为报告：\n" + validReportOutput()}, {Role: "assistant", Text: "报告已保存"}}}
	if err = ledger.Commit(&state, "fixture", nil); err != nil {
		t.Fatal(err)
	}
	result, err := ReprintTaskReportSnapshot(context.Background(), rt.store.Root, task.ID, state.ID)
	if err != nil || !result.Generation.Reused || result.Generation.SessionID != state.ID {
		t.Fatal(result, err)
	}
	if _, err = ReprintTaskReportSnapshot(context.Background(), rt.store.Root, "task_other", state.ID); err == nil {
		t.Fatal("cross-task session reused")
	}
	state.RoleID = "server-lead"
	if err = ledger.Commit(&state, "fixture", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = ReprintTaskReportSnapshot(context.Background(), rt.store.Root, task.ID, state.ID); err == nil {
		t.Fatal("non-report session reused")
	}
}

func TestSnapshotReportRequiresCompletedTask(t *testing.T) {
	rt, task, _ := reportFixture(t)
	mutateTask(t, rt.store, task.ID, func(t *Task) { t.Status = "running" })
	if _, err := ExportTaskReportSnapshot(context.Background(), rt.store.Root, task.ID); err == nil {
		t.Fatal("running task exported")
	}
}
