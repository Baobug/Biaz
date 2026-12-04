package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func TestUnfinishedReportSummaryReadsStoredFactsWithoutRunningTask(t *testing.T) {
	rt, task, _ := reportFixture(t)
	mutateTask(t, rt.store, task.ID, func(current *Task) {
		current.Status = "blocked"
		current.Report = "obsolete report text"
		current.Validation = &ValidationStage{Candidates: []ValidationCandidate{
			{FindingID: "pending_receipt", Status: "reproduced", Title: "候选观察仍然存在", Detail: "对象归属未知"},
		}}
	})
	readTask := func() []byte {
		var raw []byte
		if err := rt.store.db.QueryRow("SELECT body FROM records WHERE kind='task' AND id=?", task.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := readTask()
	mux := http.NewServeMux()
	rt.registerReportGeneration(mux)
	path := "/api/tasks/" + task.ID + "/report/summary"
	for i := 0; i < 2; i++ {
		response := call(mux, "GET", path, "")
		var summary struct {
			TaskID   string `json:"task_id"`
			Markdown string `json:"markdown"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &summary) != nil || summary.TaskID != task.ID {
			t.Fatalf("summary unavailable: %d %s", response.Code, response.Body.String())
		}
		if !strings.Contains(summary.Markdown, "候选观察仍然存在") || strings.Contains(summary.Markdown, "obsolete report text") {
			t.Fatal(summary.Markdown)
		}
	}
	if !bytes.Equal(before, readTask()) {
		t.Fatal("reading report changed the task")
	}
	if response := call(mux, "GET", "/api/tasks/missing-task/report/summary", ""); response.Code != http.StatusNotFound {
		t.Fatal(response.Code)
	}
}

func TestPublishedReportSummaryRecognizesNewObservations(t *testing.T) {
	rt, task, _ := reportFixture(t)
	rt.reporterRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) { return validReportOutput(), nil }
	if err := rt.assembleHostReport(task.ID, "summary-export", nil); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	rt.registerReportGeneration(mux)
	matches := func() bool {
		response := call(mux, "GET", "/api/tasks/"+task.ID+"/report/summary", "")
		var summary struct {
			Matches *bool `json:"matches_published"`
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &summary) != nil || summary.Matches == nil {
			t.Fatal(response.Body.String())
		}
		return *summary.Matches
	}
	if !matches() {
		t.Fatal("fresh export does not match current summary")
	}
	mutateTask(t, rt.store, task.ID, func(t *Task) {
		t.Validation = &ValidationStage{Candidates: []ValidationCandidate{{FindingID: "later", Title: "追加观察", Status: "unverified"}}}
	})
	if matches() {
		t.Fatal("new observation was hidden behind an older report")
	}
}
