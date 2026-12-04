package platform

import (
	"baiz/internal/agent"
	"context"
	"database/sql"
	"encoding/json"
	"testing"
)

func TestAcceptanceSeparatesConfirmedImpactFromRemainingWork(t *testing.T) {
	for _, variant := range []string{"baseline", "current-round-blocked", "unrelated-feature", "required-coverage", "required-features", "pending-candidate", "invalid-goal"} {
		t.Run(variant, func(t *testing.T) {
			h := newHostFixture(t)
			task, q := h.t, h.q
			task.Goal = "验证当前客户端的一条已知影响链并交付"
			task.Validation = &ValidationStage{Status: "completed", Candidates: []ValidationCandidate{{FindingID: "audit-reproduced", Status: "reproduced", Severity: "high", Title: "synthetic confirmed chain", EvidenceIDs: []string{"command-fixture"}}}}
			review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "当前目标影响已有宿主证据", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "met", Detail: "synthetic impact proof", EvidenceIDs: []string{"command-fixture"}, Kind: "impact", Outcome: "exploitable", ImpactCategory: "account_takeover"}}}
			dynamic := "performed"
			if variant == "current-round-blocked" {
				dynamic = "blocked"
			}
			if variant == "unrelated-feature" {
				task.Features = []FeatureCoverage{{ID: "optional-research", Name: "其他功能线索", Checks: []FeatureCheck{{Category: "optional", Status: "blocked"}}}}
			}
			if variant == "required-coverage" {
				review.Criteria = append(review.Criteria, GoalCriterion{Requirement: "必须完成覆盖", Status: "gap", Detail: "尚有未测项", Kind: "coverage", Outcome: "unknown", ImpactCategory: "none"})
			}
			if variant == "required-features" {
				task.Features = []FeatureCoverage{{ID: "required-feature", Checks: []FeatureCheck{{Category: "authorization", Status: "not_tested"}}}}
				review.Criteria = append(review.Criteria, GoalCriterion{Requirement: "必须完成全部功能检查", Status: "met", Detail: "model claim", EvidenceIDs: []string{"command-fixture"}, Kind: "coverage", Outcome: "observed", ImpactCategory: "none", CoverageTarget: "features"})
			}
			if variant == "pending-candidate" {
				task.Validation.Candidates = append(task.Validation.Candidates, ValidationCandidate{FindingID: "other-pending", Status: "pending"})
			}
			if variant == "invalid-goal" {
				review.GoalHash = "stale"
			}
			err := h.rt.store.transaction(func(tx *sql.Tx) error {
				if err := save(tx, "device_ui_action", "audit-ui", uiAction{ID: "audit-ui", TaskID: task.ID, ProjectID: task.ProjectID, RunID: h.run.ID, Action: "tap", Status: "completed", BeforeID: "before", AfterID: "after"}); err != nil {
					return err
				}
				return applyGoalReviewTx(tx, &task, &q, h.run, &review, dynamic)
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("variant=%s status=%s findings=%d summary=%s", variant, task.GoalReview.Status, len(task.Findings), task.GoalReview.Summary)
			wantConfirmed := 1
			if variant == "invalid-goal" {
				wantConfirmed = 0
			}
			if len(task.Findings) != wantConfirmed {
				t.Fatalf("confirmed=%d want=%d", len(task.Findings), wantConfirmed)
			}
			if variant == "baseline" || variant == "current-round-blocked" || variant == "unrelated-feature" {
				if task.GoalReview.Status != "achieved" {
					t.Fatal("proven goal blocked by unrelated state", task.GoalReview.Summary)
				}
			} else if task.GoalReview.Status == "achieved" {
				t.Fatal("unfinished requirements completed")
			}
			if variant == "required-coverage" {
				again := *task.GoalReview
				if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &again, "performed") }); err != nil {
					t.Fatal(err)
				}
				if len(task.Findings) != 1 {
					t.Fatal("promotion duplicated on retry")
				}
			}
		})
	}
}

func TestAcceptanceConfirmsAndFreezesImpactBeforePendingStageResumes(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	calls := 0
	ref := ""
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		if calls == 1 {
			return `{"summary":"two synthetic candidates","steps":[],"dynamic_validation":{"status":"performed","detail":"fixture only"},"findings":[{"title":"impact chain","severity":"high","description":"fixture"},{"title":"remaining coverage","severity":"info","description":"fixture"}]}`, nil
		}
		if calls == 2 {
			exit := 0
			if err := cb.Command(agent.CommandObservation{Command: "synthetic read-only impact check", Output: "fixture confirmed account attribution", ExitCode: &exit}); err != nil {
				return "", err
			}
			current, err := s.Task(task.ID)
			if err != nil {
				return "", err
			}
			ref = current.Commands[len(current.Commands)-1].ID
			if err = s.transaction(func(tx *sql.Tx) error {
				current.Validation.Candidates[0].Status = "reproduced"
				current.Validation.Candidates[0].EvidenceIDs = []string{ref}
				return save(tx, "task", current.ID, current)
			}); err != nil {
				return "", err
			}
		} else {
			if calls != 3 {
				t.Fatalf("unexpected run %d", calls)
			}
			if err := s.transaction(func(tx *sql.Tx) error {
				current, err := get[Task](tx, "task", task.ID)
				if err != nil {
					return err
				}
				if current.Validation.Candidates[0].Status != "reproduced" {
					t.Fatal("confirmed candidate reopened")
				}
				current.Validation.Candidates[1].Status = "blocked"
				current.Validation.Candidates[1].Detail = "unavailable fixture environment, documented remaining risk"
				return save(tx, "task", current.ID, current)
			}); err != nil {
				return "", err
			}
		}
		review := GoalReview{GoalHash: taskGoalHash(task), Status: "continue", Summary: "fixture impact confirmed; pending coverage remains", Criteria: []GoalCriterion{{Requirement: "synthetic account impact", Status: "met", Detail: "independent fixture evidence", EvidenceIDs: []string{ref}, Kind: "impact", Outcome: "exploitable", ImpactCategory: "account_takeover"}}, NextActions: []string{"finish only remaining candidate"}}
		if calls == 3 {
			review.Status = "achieved"
		}
		raw, err := json.Marshal(map[string]any{"summary": "fixture progress", "steps": []string{}, "dynamic_validation": map[string]string{"status": "blocked", "detail": "only remaining route unavailable"}, "findings": []any{}, "goal_review": review})
		return string(raw), err
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rt.tick(context.Background())
		waitRuntime(t, rt)
		if err := s.Advance(); err != nil {
			t.Fatal(err)
		}
	}
	current, err := s.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	confirmed := func(tk Task) int {
		n := 0
		for _, f := range tk.Findings {
			if f.Verdict == "verified_dynamic" {
				n++
			}
		}
		return n
	}
	if current.Status != "needs_evidence" || confirmed(current) != 1 || current.Validation.Candidates[1].Status != "pending" {
		t.Fatal("partial completion lost confirmed impact", current.Status, current.Validation)
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		archives, err := list[EvidenceArchive](tx, "evidence_archive")
		if err != nil {
			return err
		}
		if len(archives) != 1 || len(archives[0].Items) == 0 {
			t.Fatal("confirmed evidence not frozen before resume", len(archives))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Action(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	current, err = s.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 || current.Status != "completed" || confirmed(current) != 1 {
		t.Fatal("resume duplicated or lost confirmation", calls, current.Status, confirmed(current))
	}
}
