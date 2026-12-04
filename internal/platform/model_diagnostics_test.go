package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"baiz/internal/agent"
	"baiz/internal/modelapi"
)

func TestHistoricalBillingDiagnosisIsReadOnlyAndKeepsAllRuns(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	mutateTask(t, s, task.ID, func(task *Task) { task.Runtime.Provider.BaseURL = "https://open.bigmodel.cn/api/paas/v4" })
	for _, status := range []string{"failed", "completed"} {
		row := RuntimeRun{ID: "history-" + status, ProjectID: task.ProjectID, TaskID: task.ID, Module: "backend", Status: status, Error: "original rate error", ModelDiagnostics: []modelapi.Diagnostic{{HTTPStatus: 429, ProviderCode: "1113", Message: "original rate error"}}}
		if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "runtime_run", row.ID, row) }); err != nil {
			t.Fatal(err)
		}
	}
	rt := NewRuntimeIntegration(s, "fake")
	mux := http.NewServeMux()
	rt.RegisterRoutes(mux)
	w := call(mux, "GET", "/api/runtime/runs?project_id="+task.ProjectID+"&task_id="+task.ID, "")
	var rows []RuntimeRun
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != 200 || len(rows) != 2 {
		t.Fatal(w.Code, err, w.Body)
	}
	for _, row := range rows {
		if row.Status == "failed" && !strings.Contains(row.ModelDiagnosis, "欠费") {
			t.Fatal(row)
		}
		if row.Status == "completed" && row.ModelDiagnosis != "" {
			t.Fatal("successful run mislabelled", row)
		}
		if row.Error != "original rate error" {
			t.Fatal("original error changed")
		}
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		row, err := get[RuntimeRun](tx, "runtime_run", "history-failed")
		if err == nil && row.ModelDiagnosis != "" {
			t.Fatal("derived diagnosis persisted into history")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestModelDiagnosticSurvivesThreadAndFinalFailureSave(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		var runs []RuntimeRun
		if err := s.transaction(func(tx *sql.Tx) error { var err error; runs, err = list[RuntimeRun](tx, "runtime_run"); return err }); err != nil {
			return "", err
		}
		if len(runs) != 1 {
			return "", fmt.Errorf("missing run")
		}
		rt.recordModelDiagnostic(task, runs[0], modelapi.Diagnostic{ResponseID: "local-response", Operation: "responses", Phase: "http", Code: "authentication_error", HTTPStatus: 401, Message: "模型鉴权失败（HTTP 401）", Attempt: 1, Time: now()})
		if err := cb.Thread("saved-thread"); err != nil {
			return "", err
		}
		return "", fmt.Errorf("stream disconnected before completion")
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	var runs []RuntimeRun
	if err := s.transaction(func(tx *sql.Tx) error { var err error; runs, err = list[RuntimeRun](tx, "runtime_run"); return err }); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || len(runs[0].ModelDiagnostics) != 1 || !strings.Contains(runs[0].Error, "HTTP 401") || runs[0].ThreadID != "saved-thread" {
		t.Fatal(runs)
	}
	loaded, _ := s.Task(task.ID)
	found := false
	for _, ev := range loaded.Events {
		if ev.Kind == "model_error" && strings.Contains(ev.Message, "HTTP 401") {
			found = true
		}
	}
	if !found {
		t.Fatal("safe diagnostic missing from timeline")
	}
}
