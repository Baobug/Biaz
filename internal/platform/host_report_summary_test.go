package platform

import (
	"strings"
	"testing"
)

func TestProgressHostReportKeepsUnpromotedObservationsVisible(t *testing.T) {
	h := newHostFixture(t)
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Status = "needs_evidence"
		task.Evidence = []Evidence{{ID: "proof-m", Kind: "host_confirmed", Title: "本次记录"}}
		task.Findings = []Finding{
			{ID: "finding-m", Title: "中危已确认", Severity: "medium", Verdict: "verified_dynamic", Acceptance: "关联候选 cand-10", DynamicValidation: &DynamicValidation{Status: "verified", Detail: "已确认", EvidenceIDs: []string{"proof-m"}}},
			{ID: "stale", Title: "缺少证据的旧记录", Severity: "high", Verdict: "verified_dynamic", DynamicValidation: &DynamicValidation{Status: "verified", Detail: "旧记录", EvidenceIDs: []string{"unresolved"}}},
		}
		task.Validation.Candidates = []ValidationCandidate{
			{FindingID: "cand-1", Title: "独立的已复现观察", Status: "reproduced", Detail: "仅确认本地现象", EvidenceIDs: []string{"command-fixture"}},
			{FindingID: "cand-10", Title: "并入中危的候选", Status: "reproduced", EvidenceIDs: []string{"proof-m"}},
			{FindingID: "blocked", Title: "设备离线的检查项", Status: "blocked", Detail: "设备离线"},
			{FindingID: "negative", Title: "未复现的观察", Status: "not_reproduced", Detail: "正常对照"},
		}
	})
	if err := h.rt.assembleHostReport(h.t.ID, h.run.ID, nil); err != nil {
		t.Fatal(err)
	}
	task, err := h.rt.store.Task(h.t.ID)
	if err != nil {
		t.Fatal(err)
	}
	summary, _, ok := strings.Cut(task.Report, "## 目标信息")
	if !ok {
		t.Fatal("missing body after summary")
	}
	for _, text := range []string{"已确认漏洞 1 项", "中危 1 项", "中危已确认", "独立的已复现观察", "设备离线的检查项"} {
		if !strings.Contains(summary, text) {
			t.Errorf("first-page summary missing %q: %s", text, summary)
		}
	}
	for _, text := range []string{"并入中危的候选", "未复现的观察"} {
		if strings.Contains(summary, text) {
			t.Errorf("%q counted a second time or counted as pending", text)
		}
	}
	if strings.Count(task.Report, "宿主动态确认") != 1 {
		t.Fatal("only a verdict with host evidence belongs in the confirmed detail", task.Report)
	}
	if !strings.Contains(task.Report, "未复现的观察") {
		t.Fatal("historical negative observation missing")
	}
}
