package platform

import "testing"

// A shared reference and an impact label do not establish a vulnerability.
func TestImpactPromotionRejectsLegacyKeywords(t *testing.T) {
	for _, criterion := range []GoalCriterion{
		{Requirement: "确认自有测试账号登录态正常", Status: "met", Detail: "正常登录", EvidenceIDs: []string{"normal-login"}},
	} {
		task := promotionTask([]GoalCriterion{criterion}, []ValidationCandidate{{FindingID: "normal", Status: "reproduced", Severity: "info", EvidenceIDs: []string{"normal-login"}}})
		if promoteConfirmedFindings(&task) || len(task.Findings) != 0 {
			t.Fatalf("ordinary shared observation promoted: %+v", task.Findings)
		}
	}
}
