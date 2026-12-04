package platform

import (
	"strings"
	"testing"
)

func promotionTask(criteria []GoalCriterion, candidates []ValidationCandidate) Task {
	return Task{
		ID:         "task_promotion",
		Goal:       "B. 账号接管闭环",
		Validation: &ValidationStage{Candidates: candidates},
		GoalReview: &GoalReview{Status: "achieved", Criteria: criteria},
	}
}

func TestPromoteConfirmedFindingsRequiresMetImpactAndSharedEvidence(t *testing.T) {
	reproduced := ValidationCandidate{FindingID: "candidate_b", Status: "reproduced", Severity: "info", Title: "组合假设", Detail: "通过页面可控入口外带 access_key", EvidenceIDs: []string{"probe_shared", "flow_child"}}
	blocked := ValidationCandidate{FindingID: "candidate_blocked", Status: "blocked", Severity: "info", Title: "阻塞候选", Detail: "未进入目标路径", EvidenceIDs: []string{"probe_shared"}}
	metB := GoalCriterion{Requirement: "B. 账号接管：凭证到达受控测试端并独立确权", Status: "met", Detail: "受控端收到 access_key，只读身份接口确认归属", EvidenceIDs: []string{"probe_shared", "flow_identity"}, Kind: "impact", Outcome: "exploitable", ImpactCategory: "account_takeover"}
	metDelivery := GoalCriterion{Requirement: "触发方式收敛为点链接/收消息", Status: "met", Detail: "深链稳定进入目标页面", EvidenceIDs: []string{"probe_shared"}}
	noShared := GoalCriterion{Requirement: "B. 账号接管：凭证到达受控测试端", Status: "met", Detail: "结论未引用候选证据", EvidenceIDs: []string{"flow_identity"}, Kind: "impact", Outcome: "exploitable", ImpactCategory: "account_takeover"}
	gap := metB
	gap.Status = "gap"

	for name, tc := range map[string]struct {
		criteria   []GoalCriterion
		candidates []ValidationCandidate
		want       bool
	}{
		"impact criterion with shared evidence promotes":            {[]GoalCriterion{metB}, []ValidationCandidate{reproduced, blocked}, true},
		"delivery criterion alone does not promote":                 {[]GoalCriterion{metDelivery}, []ValidationCandidate{reproduced}, false},
		"impact criterion without shared evidence does not promote": {[]GoalCriterion{noShared}, []ValidationCandidate{reproduced}, false},
		"gap criterion does not promote":                            {[]GoalCriterion{gap}, []ValidationCandidate{reproduced}, false},
		"blocked candidate does not promote":                        {[]GoalCriterion{metB}, []ValidationCandidate{blocked}, false},
	} {
		t.Run(name, func(t *testing.T) {
			task := promotionTask(tc.criteria, tc.candidates)
			got := promoteConfirmedFindings(&task)
			if got != tc.want || tc.want != (len(task.Findings) == 1) {
				t.Fatalf("promoted=%v findings=%d", got, len(task.Findings))
			}
		})
	}
}

func TestPromoteConfirmedFindingsRegistersVerifiedFindingOnce(t *testing.T) {
	task := promotionTask(
		[]GoalCriterion{
			{Requirement: "B. 账号接管：凭证到达受控测试端并独立确权", Status: "met", Detail: "受控端收到 access_key，只读身份接口确认归属", EvidenceIDs: []string{"probe_shared", "flow_identity"}, Kind: "impact", Outcome: "exploitable", ImpactCategory: "account_takeover"},
			{Requirement: "仅客户端漏洞挖掘；服务端仅做凭证取得后的只读身份归属核对", Status: "met", Detail: "仅一次只读接口", EvidenceIDs: []string{"probe_shared"}},
		},
		[]ValidationCandidate{
			{FindingID: "candidate_b", Status: "reproduced", Severity: "info", Title: "组合假设", Detail: "页面可控入口外带 access_key", EvidenceIDs: []string{"probe_shared", "flow_child"}},
			{FindingID: "candidate_other", Status: "reproduced", Severity: "info", Title: "无共用证据", Detail: "不参与提升", EvidenceIDs: []string{"probe_other"}},
		},
	)
	if !promoteConfirmedFindings(&task) || len(task.Findings) != 1 {
		t.Fatalf("want one promoted finding, got %d", len(task.Findings))
	}
	f := task.Findings[0]
	if f.Verdict != "verified_dynamic" || f.DynamicValidation == nil || f.DynamicValidation.Status != "verified" {
		t.Fatalf("wrong verdict: %+v", f)
	}
	if f.Severity != "high" {
		t.Fatalf("confirmed impact must not keep research severity: %s", f.Severity)
	}
	if status := findingDynamicStatus(task, f); status != "verified" {
		t.Fatalf("host proof not linked to task evidence: %s", status)
	}
	if !strings.Contains(f.Title, "账号接管") || strings.Contains(f.Acceptance, "candidate_other") {
		t.Fatalf("wrong title/provenance: %+v", f)
	}
	for _, ref := range []string{"probe_shared", "flow_identity", "flow_child"} {
		if !sharedEvidence([]string{ref}, f.EvidenceIDs) {
			t.Fatalf("missing evidence %s: %v", ref, f.EvidenceIDs)
		}
	}
	if !strings.Contains(task.GoalReview.Summary, "宿主验收复核：已将满足影响条目的已复现候选提升") {
		t.Fatalf("goal summary must disclose host promotion: %s", task.GoalReview.Summary)
	}
	if promoteConfirmedFindings(&task) || len(task.Findings) != 1 {
		t.Fatalf("promotion must be idempotent: %d", len(task.Findings))
	}
	if strings.Count(task.GoalReview.Summary, "宿主验收复核：已将满足影响条目的已复现候选提升") != 1 {
		t.Fatalf("promotion note duplicated: %s", task.GoalReview.Summary)
	}
}
