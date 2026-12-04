package platform

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func impactFixtureCriterion() GoalCriterion {
	return GoalCriterion{Requirement: "读取他人订单", Status: "met", Detail: "自有测试对象的跨身份差分与接收事实", EvidenceIDs: []string{"host-shared"}, Kind: "impact", Outcome: "exploitable", ImpactCategory: "authorization_bypass"}
}

func TestStructuredCriterionControlsPromotionInsteadOfKeywords(t *testing.T) {
	for _, tc := range []struct {
		name              string
		change            func(*GoalCriterion)
		candidateStatus   string
		differentEvidence bool
		want              bool
	}{
		{name: "impact without legacy keywords", want: true},
		{name: "protected result never promotes", change: func(c *GoalCriterion) { c.Requirement = "未授权访问被拦截"; c.Outcome = "protected" }},
		{name: "delivery does not promote even with impact words", change: func(c *GoalCriterion) {
			c.Requirement = "账号接管投递链接"
			c.Kind = "delivery"
			c.ImpactCategory = "none"
		}},
		{name: "coverage does not promote", change: func(c *GoalCriterion) {
			c.Requirement = "登录态正常且隐私检查已覆盖"
			c.Kind = "coverage"
			c.Outcome = "protected"
			c.ImpactCategory = "none"
		}},
		{name: "exclusion does not promote", change: func(c *GoalCriterion) { c.Kind = "exclusion"; c.Outcome = "not_applicable"; c.ImpactCategory = "none" }},
		{name: "unknown outcome does not promote", change: func(c *GoalCriterion) { c.Outcome = "unknown" }},
		{name: "observed result is not exploitable", change: func(c *GoalCriterion) { c.Outcome = "observed" }},
		{name: "gap impact does not promote", change: func(c *GoalCriterion) { c.Status = "gap" }},
		{name: "missing category cannot fall back to keywords", change: func(c *GoalCriterion) { c.Requirement = "账号接管"; c.ImpactCategory = "" }},
		{name: "invalid category cannot fall back", change: func(c *GoalCriterion) { c.Requirement = "账号接管"; c.ImpactCategory = "unregistered" }},
		{name: "blocked candidate unchanged", candidateStatus: "blocked"},
		{name: "no shared evidence", differentEvidence: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			criterion := impactFixtureCriterion()
			if tc.change != nil {
				tc.change(&criterion)
			}
			status := "reproduced"
			if tc.candidateStatus != "" {
				status = tc.candidateStatus
			}
			refs := []string{"host-shared"}
			if tc.differentEvidence {
				refs = []string{"different-host-proof"}
			}
			task := promotionTask([]GoalCriterion{criterion}, []ValidationCandidate{{FindingID: "semantic-candidate", Status: status, Severity: "info", EvidenceIDs: refs}})
			if got := promoteConfirmedFindings(&task); got != tc.want {
				t.Fatalf("promoted=%v want=%v findings=%v", got, tc.want, task.Findings)
			}
		})
	}
}

func TestStructuredImpactSeverityUsesCategoryAndHighestContributor(t *testing.T) {
	for _, tc := range []struct{ category, base string }{
		{"information_disclosure", "low"}, {"privacy_disclosure", "medium"}, {"authorization_bypass", "medium"}, {"arbitrary_file_read", "medium"}, {"data_tampering", "medium"}, {"denial_of_service", "medium"},
		{"code_execution", "high"}, {"account_takeover", "high"}, {"privilege_escalation", "high"}, {"arbitrary_file_write", "high"},
	} {
		t.Run(tc.category, func(t *testing.T) {
			criterion := impactFixtureCriterion()
			criterion.ImpactCategory = tc.category
			task := promotionTask([]GoalCriterion{criterion}, []ValidationCandidate{{FindingID: "low-candidate", Status: "reproduced", Severity: "info", EvidenceIDs: []string{"host-shared"}}})
			if !promoteConfirmedFindings(&task) || task.Findings[0].Severity != tc.base {
				t.Fatal(task.Findings)
			}
			if !strings.Contains(task.Findings[0].Acceptance, "基础等级="+tc.base) || !strings.Contains(task.Findings[0].Acceptance, tc.category) {
				t.Fatal("rating was not auditable", task.Findings[0].Acceptance)
			}
			if promoteConfirmedFindings(&task) || len(task.Findings) != 1 || len(task.Evidence) != 1 {
				t.Fatal("structured promotion is not idempotent")
			}
		})
	}
	criterion := impactFixtureCriterion()
	criterion.ImpactCategory = "privacy_disclosure"
	task := promotionTask([]GoalCriterion{criterion}, []ValidationCandidate{
		{FindingID: "low", Status: "reproduced", Severity: "low", EvidenceIDs: []string{"host-shared"}},
		{FindingID: "critical", Status: "reproduced", Severity: "critical", EvidenceIDs: []string{"host-shared"}},
		{FindingID: "not-contributing", Status: "reproduced", Severity: "critical", EvidenceIDs: []string{"other"}},
	})
	if !promoteConfirmedFindings(&task) || task.Findings[0].Severity != "critical" || !strings.Contains(task.Findings[0].Acceptance, "贡献候选最高=critical") {
		t.Fatal(task.Findings)
	}
	// An unrelated high candidate must not raise an information-disclosure finding.
	criterion.ImpactCategory = "information_disclosure"
	task = promotionTask([]GoalCriterion{criterion}, []ValidationCandidate{{FindingID: "contributor", Status: "reproduced", Severity: "info", EvidenceIDs: []string{"host-shared"}}, {FindingID: "unrelated", Status: "reproduced", Severity: "critical", EvidenceIDs: []string{"other"}}})
	if !promoteConfirmedFindings(&task) || task.Findings[0].Severity != "low" {
		t.Fatal(task.Findings)
	}
}

func TestHistoricalCriteriaCannotAutomaticallyPromoteByKeyword(t *testing.T) {
	for _, requirement := range []string{"账号接管", "未授权访问被拦截"} {
		task := promotionTask([]GoalCriterion{{Requirement: requirement, Status: "met", Detail: "历史条目", EvidenceIDs: []string{"legacy-proof"}}}, []ValidationCandidate{{FindingID: "legacy", Status: "reproduced", Severity: "low", EvidenceIDs: []string{"legacy-proof"}}})
		if promoteConfirmedFindings(&task) || len(task.Findings) != 0 {
			t.Fatal("historical keyword promoted without proof", task.Findings)
		}
	}
	var explicitEmpty GoalCriterion
	if err := json.Unmarshal([]byte(`{"requirement":"账号接管","status":"met","kind":"","outcome":"","impact_category":"","evidence_ids":["legacy-proof"]}`), &explicitEmpty); err != nil {
		t.Fatal(err)
	}
	task := promotionTask([]GoalCriterion{explicitEmpty}, []ValidationCandidate{{FindingID: "legacy", Status: "reproduced", Severity: "info", EvidenceIDs: []string{"legacy-proof"}}})
	if promoteConfirmedFindings(&task) {
		t.Fatal("explicit malformed fields fell back to keyword promotion")
	}
	var historical GoalCriterion
	if err := json.Unmarshal([]byte(`{"requirement":"账号接管","status":"met","detail":"historical","evidence_ids":["legacy-proof"]}`), &historical); err != nil {
		t.Fatal(err)
	}
	task = promotionTask([]GoalCriterion{historical}, []ValidationCandidate{{FindingID: "legacy", Status: "reproduced", Severity: "info", EvidenceIDs: []string{"legacy-proof"}}})
	if promoteConfirmedFindings(&task) || historical.hasSemantics() {
		t.Fatal("historical JSON must remain readable without automatic promotion")
	}
}

func TestStructuredGoalAcceptanceDistinguishesExploitableAndProtected(t *testing.T) {
	for _, outcome := range []string{"exploitable", "protected"} {
		t.Run(outcome, func(t *testing.T) {
			h := newHostFixture(t)
			task, queue := h.t, h.q
			if err := h.rt.store.transaction(func(tx *sql.Tx) error {
				return save(tx, "device_ui_action", "impact-ui", uiAction{ID: "impact-ui", ProjectID: task.ProjectID, TaskID: task.ID, Status: "completed", Action: "tap", BeforeID: "before", AfterID: "after"})
			}); err != nil {
				t.Fatal(err)
			}
			task.Validation.Candidates = []ValidationCandidate{{FindingID: "order-candidate", Status: "reproduced", Severity: "info", EvidenceIDs: []string{"command-fixture"}}}
			criterion := impactFixtureCriterion()
			criterion.Outcome = outcome
			criterion.EvidenceIDs = []string{"command-fixture"}
			if outcome == "protected" {
				criterion.Requirement = "未授权访问被拦截"
			}
			review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "按结构化语义核对结果", Criteria: []GoalCriterion{criterion}}
			if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &queue, h.run, &review, "performed") }); err != nil {
				t.Fatal(err)
			}
			if task.GoalReview.Status != "achieved" {
				t.Fatal(task.GoalReview)
			}
			if outcome == "exploitable" {
				if len(task.Findings) != 1 || task.Findings[0].Severity != "medium" {
					t.Fatal(task.Findings)
				}
			} else if len(task.Findings) != 0 {
				t.Fatal("protected result became a vulnerability", task.Findings)
			}
		})
	}
}

func TestGoalSemanticsValidatedInDecoderAndHostAcceptance(t *testing.T) {
	criterion := impactFixtureCriterion()
	raw, _ := json.Marshal(map[string]any{"summary": "observed", "steps": []string{}, "dynamic_validation": map[string]string{"status": "performed", "detail": "observed"}, "findings": []any{}, "goal_review": GoalReview{Status: "achieved", Criteria: []GoalCriterion{criterion}}})
	if _, err := decodeRuntimeResult(string(raw), false, true); err != nil {
		t.Fatal(err)
	}
	criterion.Outcome = "unsupported"
	raw, _ = json.Marshal(map[string]any{"summary": "observed", "dynamic_validation": map[string]string{"status": "performed", "detail": "observed"}, "goal_review": GoalReview{Status: "achieved", Criteria: []GoalCriterion{criterion}}})
	if _, err := decodeRuntimeResult(string(raw), false, true); err == nil || !strings.Contains(err.Error(), "outcome") {
		t.Fatal("decoder did not report semantic field error", err)
	}
	h := newHostFixture(t)
	task, queue := h.t, h.q
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return save(tx, "device_ui_action", "semantic-ui", uiAction{ID: "semantic-ui", TaskID: task.ID, ProjectID: task.ProjectID, Action: "tap", Status: "completed", BeforeID: "before", AfterID: "after"})
	}); err != nil {
		t.Fatal(err)
	}
	criterion.EvidenceIDs = []string{"command-fixture"}
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "invalid semantic metadata", Criteria: []GoalCriterion{criterion}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &queue, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.GoalReview.Status == "achieved" || task.GoalReview.Criteria[0].Status != "gap" || len(task.Findings) != 0 {
		t.Fatal("invalid semantics passed acceptance", task.GoalReview)
	}
}

func TestAllModelVisibleGoalContractsDescribeStructuredSemantics(t *testing.T) {
	for name, text := range map[string]string{"policy": goalReviewPolicy(), "handoff": runtimeBootstrapPrompt(validationModule), "repair": resultRepairPrompt("fixture", fmt.Errorf("fixture error"), 1)} {
		for _, field := range []string{"kind", "outcome", "impact_category", "coverage_target", "exploitable", "protected", "authorization_bypass", "privacy_disclosure"} {
			if !strings.Contains(text, field) {
				t.Errorf("%s missing contract field %s", name, field)
			}
		}
	}
}
