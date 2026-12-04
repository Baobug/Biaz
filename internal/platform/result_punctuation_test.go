package platform

import (
	"encoding/json"
	"testing"
)

func TestPunctuationRepairRetainsValuesAndRefusesOtherMalformedData(t *testing.T) {
	raw := `{"summary":"真实结果","steps":[],"dynamic_validation":{"status":"performed","detail":"保持原观察与标记。","},"findings":[],"goal_review":{"status":"blocked","criteria":[{"status":"gap"}]}}`
	fixed, ok := repairResultPunctuation(raw)
	if !ok {
		t.Fatal("known orphan delimiter not repaired")
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(fixed), &v); err != nil {
		t.Fatal(err)
	}
	dynamic := v["dynamic_validation"].(map[string]any)
	if dynamic["detail"] != "保持原观察与标记。" || dynamic["status"] != "performed" || v["goal_review"].(map[string]any)["status"] != "blocked" {
		t.Fatal("format repair changed facts", fixed)
	}
	for _, untouched := range []string{
		`{"dynamic_validation":{"detail":"valid \",\"} text"}}`,
		`{"summary":"missing ending`,
		`{"other":{"detail":"observation","},"findings":[]}`,
		`{"dynamic_validation":{"detail":42,"},"findings":[]}`,
		`{"dynamic_validation":{"detail":"value","},"findings":[],"also":}`,
	} {
		if _, changed := repairResultPunctuation(untouched); changed {
			t.Fatal("unsafe broad JSON repair", untouched)
		}
	}
}
