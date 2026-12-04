package platform

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoalUpdatePreservesEvidenceAndInvalidatesPreviousAcceptance(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "reverse")
	old := taskGoalHash(task)
	mutateTask(t, s, task.ID, func(v *Task) {
		v.Status = "needs_evidence"
		v.GoalReview = &GoalReview{GoalHash: old, Status: "continue", Round: 4, ProgressKey: "old-progress"}
		v.Evidence = append(v.Evidence, Evidence{ID: "existing", Kind: "probe", Content: "observed fact"})
		v.Validation.Candidates = []ValidationCandidate{{FindingID: "done", Status: "reproduced"}, {FindingID: "new", Status: "needs_evidence"}}
	})
	goal := "当前模拟器验证即可；允许ADB辅助触发公开入口，禁止以Root直接读文件冒充漏洞。"
	updated, err := s.UpdateTaskGoal(task.ID, goal, old, "用户明确模拟器验收环境")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Goal != goal || updated.Status != "needs_evidence" || updated.GoalReview.GoalHash == old || updated.GoalReview.ProgressKey != "" || updated.GoalReview.Round != 0 {
		t.Fatal(updated.GoalReview, updated.Status)
	}
	if len(updated.Evidence) != 2 || updated.Evidence[0].ID != "existing" || updated.Evidence[1].Kind != "goal_revision" || updated.Validation.Candidates[0].Status != "reproduced" {
		t.Fatal("goal edit destroyed facts", updated.Evidence, updated.Validation)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		if taskGoalEvidenceTx(tx, updated, updated.Evidence[1].ID) {
			t.Fatal("user goal text became verification proof")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	q, err := s.Queue()
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Running) > 0 || len(q.Waiting) > 0 {
		t.Fatal("goal update automatically started work", q)
	}
	if !strings.Contains(updated.Methodology.ClientAcceptance, "task-goal.md") || strings.Contains(updated.Methodology.ClientAcceptance, "最终需生产包") {
		t.Fatal(updated.Methodology)
	}
	if _, err = s.UpdateTaskGoal(task.ID, "stale edit", old, ""); err == nil {
		t.Fatal("stale fingerprint replaced a user goal")
	}
	current, _ := s.Task(task.ID)
	if current.Goal != goal {
		t.Fatal("failed CAS mutated goal")
	}
}

func TestGoalUpdateHTTPRejectsActiveWorkerAndAcceptsSuspendedTask(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	h := testHandler(t, s)
	raw, _ := json.Marshal(map[string]string{"goal": "以模拟器实测和真实证据验收", "expected_goal_hash": taskGoalHash(task), "reason": "用户修订"})
	mutateTask(t, s, task.ID, func(v *Task) { v.Status = "running" })
	if r := call(h, "PUT", "/api/tasks/"+task.ID+"/goal", string(raw)); r.Code != 409 {
		t.Fatal("active worker rewrote its acceptance", r.Code, r.Body.String())
	}
	mutateTask(t, s, task.ID, func(v *Task) { v.Status = "paused" })
	if r := call(h, "PUT", "/api/tasks/"+task.ID+"/goal", string(raw)); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestTaskGoalAuthorityReachesRootChildAndPendingHandoff(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	task.Runtime.Subagents = []RuntimeItem{{ID: "test-child", Name: "test child", Content: "旧模板：必须无Root生产设备", Role: "specialist", Enabled: true}}
	task.Validation = &ValidationStage{Candidates: []ValidationCandidate{{FindingID: "new-one", SourceID: "new-one", Title: "缺结构化交接", Status: "needs_evidence"}, {FindingID: "done", Status: "reproduced"}}}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	spec, _, err := rt.prepare(task, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{spec.System, nativeRoleText(spec, "test-child")} {
		if !strings.Contains(text, "当前用户验收目标优先") || !strings.Contains(text, "强制放行") {
			t.Fatal("acceptance authority lost")
		}
	}
	raw, err := os.ReadFile(filepath.Join(spec.Workspace, "handoff/backend/pending-validation.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "new-one") || strings.Contains(string(raw), `"finding_id": "done"`) {
		t.Fatal("pending handoff ignored needs_evidence", string(raw))
	}
	if !strings.Contains(runtimeBootstrapPrompt(validationModule), "最终JSON必须包含goal_review") {
		t.Fatal("bootstrap omitted acceptance contract")
	}
}
