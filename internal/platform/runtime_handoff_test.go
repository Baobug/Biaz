package platform

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/research"
)

func TestHandoffPreservesFullGoalAndCheckpointWithoutPromptReplay(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	task.Goal = strings.Repeat("完整验收约束。", 10000)
	task.Commands = []CommandObservation{{Output: strings.Repeat("large-command-output", 1000)}}
	task.Features = []FeatureCoverage{{Name: "retained-coverage"}}
	task.Findings = []Finding{{ID: "finding_local", Title: "retained-finding"}}
	task.CapabilityUses = []CapabilityUse{{Kind: "agent", Source: "native_agent", RunID: "paused_run", ThreadID: "child", Name: "expert", Status: "failed"}}
	if err := s.transaction(func(tx *sql.Tx) error {
		if err := save(tx, "runtime_run", "paused_run", RuntimeRun{ID: "paused_run", TaskID: task.ID, Module: "backend", Status: "paused", Error: "preserved-error", Output: strings.Repeat("large-upstream-output", 1000)}); err != nil {
			return err
		}
		return save(tx, "runtime_run", "foreign_run", RuntimeRun{ID: "foreign_run", TaskID: "foreign", Module: "backend", Status: "failed", Error: "foreign-data"})
	}); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	spec, _, err := rt.prepare(task, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		raw, err := os.ReadFile(filepath.Join(spec.Workspace, path))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if string(read("task-goal.md")) != task.Goal {
		t.Fatal("full user constraints were truncated")
	}
	var h runtimeHandoff
	if err = json.Unmarshal(read("handoff/backend/context.json"), &h); err != nil {
		t.Fatal(err)
	}
	if len(h.Runs) != 1 || h.Runs[0].ID != "paused_run" || filepath.ToSlash(h.Runs[0].Output) != "artifacts/runs/paused_run.txt" || !strings.Contains(string(read(h.Resume)), "expert") {
		t.Fatal("failed upstream worker lost in handoff", h)
	}
	if !strings.Contains(string(read(h.Findings)), "retained-finding") || !strings.Contains(string(read(h.Coverage)), "retained-coverage") {
		t.Fatal("on-demand inputs lost")
	}
	initialInstructions := read("AGENTS.md")
	if strings.Contains(string(initialInstructions), "preserved-error") || strings.Contains(string(initialInstructions), "断点续跑（平台注入）") {
		t.Fatal("changing retry state rewrites the stable instruction prefix")
	}
	if err := workspaceWrite(spec.Workspace, h.Checkpoint, []byte("checkpoint-from-worker")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rt.prepare(task, "backend", "", nil); err != nil {
		t.Fatal(err)
	}
	if string(read(h.Checkpoint)) != "checkpoint-from-worker" {
		t.Fatal("retry overwrote the worker checkpoint")
	}
	context := string(read("task-context.json"))
	if strings.Contains(context, task.Goal) {
		t.Fatal("full user request duplicated in the startup index")
	}
	for _, repeated := range []string{"large-command-output", "retained-finding", "retained-coverage", "large-upstream-output"} {
		if strings.Contains(context, repeated) || strings.Contains(string(read("handoff/backend/context.json")), repeated) {
			t.Fatal("large input replayed in startup index", repeated)
		}
	}
	for _, module := range []string{"backend", "reverse", validationModule} {
		prompt := runtimeBootstrapPrompt(module)
		if len(prompt) > 4096 || !strings.Contains(prompt, "task-goal.md") || !strings.Contains(prompt, "handoff/"+module+"/context.json") {
			t.Fatal("unbounded or incomplete bootstrap", module, len(prompt))
		}
	}
}

func TestValidationResumeListsHostPendingWork(t *testing.T) {
	task := Task{Validation: &ValidationStage{Candidates: []ValidationCandidate{
		{FindingID: "intel_pending", Title: "待验证线索", Status: "pending"},
		{FindingID: "intel_running", Title: "进行中线索", Status: "running"},
		{FindingID: "intel_done", Title: "已复现线索", Status: "reproduced"},
	}}}
	text := validationResumeText(task, []runtimeHandoffRun{
		{ID: "run_ok", Status: "completed"},
		{ID: "run_bad", Status: "failed", Error: "动态验证未提交全部候选的逐项结果：intel_pending"},
	})
	for _, want := range []string{"2 条", "intel_pending", "intel_running", "validation_status", "上轮失败原因"} {
		if !strings.Contains(text, want) {
			t.Fatal("resume lacks host truth", want, text)
		}
	}
	if strings.Contains(text, "intel_done") {
		t.Fatal("terminal candidate listed as pending work", text)
	}
	if validationResumeText(Task{Validation: &ValidationStage{Candidates: []ValidationCandidate{{FindingID: "x", Status: "blocked"}}}}, nil) != "" {
		t.Fatal("all-terminal validation still emits pending warning")
	}
}

func TestValidationResumePromptCarriesPendingListOnResumedThread(t *testing.T) {
	h := newHostFixture(t)
	h.t.Validation.Candidates = []ValidationCandidate{{FindingID: "intel_resume", Title: "待续验证线索", Status: "pending"}}
	// The first validation run reads handoff files on a fresh thread; only a
	// thread with an earlier validation run needs the list in the user turn.
	if got := h.rt.validationResumePrompt(h.t); got != "" {
		t.Fatal("first run should not receive a resume prompt", got)
	}
	prior := RuntimeRun{ID: "run_prior_resume", ProjectID: h.t.ProjectID, TaskID: h.t.ID, QueueID: h.q.ID, Module: validationModule, Status: "failed", Error: "动态验证未提交全部候选的逐项结果：intel_resume", CreatedAt: now(), UpdatedAt: now()}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "runtime_run", prior.ID, prior) }); err != nil {
		t.Fatal(err)
	}
	got := h.rt.validationResumePrompt(h.t)
	for _, want := range []string{"intel_resume", "validation_status", "上轮失败原因", "动态验证未提交全部候选"} {
		if !strings.Contains(got, want) {
			t.Fatal("resume prompt lacks host truth", want, got)
		}
	}
}

func TestFinishValidationStageListsEveryPendingCandidate(t *testing.T) {
	s := testStore(t)
	if err := s.transaction(func(tx *sql.Tx) error {
		task := Task{ID: "task_fixture", Module: "backend", Validation: &ValidationStage{Status: "running", Candidates: []ValidationCandidate{
			{FindingID: "intel_a", Status: "pending"},
			{FindingID: "intel_done", Status: "reproduced"},
			{FindingID: "intel_b", Status: "pending"},
			{FindingID: "intel_c", Status: "running"},
		}}}
		err := finishValidationStage(tx, &task, "run_fixture", "summary")
		if err == nil {
			t.Fatal("stage completed while candidates are non-terminal")
		}
		var needs *needsEvidenceError
		if !errors.As(err, &needs) {
			t.Fatal("incomplete stage must park for resume instead of failing the task", err)
		}
		for _, want := range []string{"intel_a", "intel_b", "intel_c", "validation_status"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatal("pending list incomplete", want, err)
			}
		}
		if strings.Contains(err.Error(), "intel_done") {
			t.Fatal("terminal candidate reported as pending", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestValidationResearchPlanIsScopedMetadataAndKeepsUnknown(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	other := testTask(t, s, p, "backend")
	for _, v := range []struct {
		taskID, name, kind string
		truth              research.Truth
	}{{task.ID, "open-lead", "note", research.Unknown}, {task.ID, "disproved", "note", research.False}, {task.ID, "private-credential", "token", research.Unknown}, {other.ID, "foreign-lead", "note", research.Unknown}} {
		if _, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: v.taskID, Type: v.kind, Name: v.name, Value: "large-or-secret-value-must-stay-out-of-handoff", Source: "synthetic code reference", Research: &research.Record{Kind: "weak_signal", Truth: v.truth}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		plan, err := validationResearchPlan(tx, task)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(plan)
		if len(plan) != 1 || plan[0].Title != "open-lead" || plan[0].SourceKind != "intelligence" || plan[0].SourceID != plan[0].FindingID || strings.Contains(string(raw), "large-or-secret-value") {
			t.Fatal("lost lead, foreign/secret leak or synthetic finding", string(raw))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	current, _ := s.Task(task.ID)
	if len(current.Findings) != 0 {
		t.Fatal("research became an accepted finding")
	}
}
