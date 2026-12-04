package platform

import (
	"database/sql"
	"testing"

	"baiz/internal/research"
)

func TestAutomationBaselineEncryptedIntelIsNotAnEmptyPlaceholder(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "reverse")
	intel, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "credential", Name: "synthetic credential observation", Value: "synthetic-local-test-credential", Source: "synthetic fixture", Research: &research.Record{Kind: "weak_signal", Truth: research.Unknown}})
	if err != nil || !intel.Encrypted {
		t.Fatal("encrypted fixture could not be created", err)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		candidate := ValidationCandidate{FindingID: intel.ID, SourceKind: "intelligence", SourceID: intel.ID}
		if emptyIntelCandidateTx(tx, candidate) {
			t.Fatal("encrypted observations were classified as empty metadata")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAutomationBaselineAchievedDoesNotReopenRequestedBlockedCandidates(t *testing.T) {
	h := newHostFixture(t)
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return save(tx, "device_ui_action", "baseline-ui", uiAction{ID: "baseline-ui", TaskID: h.t.ID, ProjectID: h.t.ProjectID, RunID: h.run.ID, Action: "tap", Status: "completed", BeforeID: "before", AfterID: "after"})
	}); err != nil {
		t.Fatal(err)
	}
	task, queue := h.t, h.q
	queue.Status = "completed" // Executor finishes the run before applying goal acceptance.
	task.Validation.Candidates = []ValidationCandidate{{FindingID: "documented-blocked", Status: "blocked", Detail: "Excluded prerequisite, retained for audit"}}
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "host evidence and deliverables checked", Criteria: []GoalCriterion{{Requirement: "交付与范围核对", Status: "met", Detail: "已核对真实记录", EvidenceIDs: []string{"command-fixture"}}}, RetryCandidateIDs: []string{"documented-blocked"}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return applyGoalReviewTx(tx, &task, &queue, h.run, &review, "performed")
	}); err != nil {
		t.Fatal(err)
	}
	if task.Status != "completed" || queue.Status != "completed" || task.GoalReview.Status != "achieved" || task.Validation.Candidates[0].Status != "blocked" {
		t.Fatal("achieved acceptance reopened a terminal candidate", task.Status, queue.Status, task.Validation.Candidates)
	}
}
