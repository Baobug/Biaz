package intelmcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOutputBudgetKeepsCompleteFileAndDetectsTampering(t *testing.T) {
	t.Chdir(t.TempDir())
	text := `{"total":20,"next_offset":20,"content":"` + strings.Repeat("完整数据", 4000) + `"}`
	bounded, err := budgetToolText("skill_load", text)
	if err != nil || len(bounded) > 8192 {
		t.Fatal(len(bounded), err)
	}
	var value map[string]any
	if json.Unmarshal([]byte(bounded), &value) != nil || value["partial"] != true {
		t.Fatal(bounded)
	}
	path := value["full_result_path"].(string)
	raw, _ := os.ReadFile(path)
	if string(raw) != text {
		t.Fatal("lost full result")
	}
	os.WriteFile(path, []byte("tampered"), 0600)
	if _, err := budgetToolText("skill_load", text); err == nil {
		t.Fatal("reused modified result")
	}
}
func TestIntelligenceBudgetUsesIDsWithoutSpillingSecrets(t *testing.T) {
	t.Chdir(t.TempDir())
	value := map[string]any{"total": 100, "offset": 0, "items": []any{map[string]any{"id": "intel-id", "type": "token", "value": strings.Repeat("private-secret", 3000)}}}
	raw, _ := json.Marshal(value)
	bounded, err := budgetToolText("intel_list", string(raw))
	if err != nil || strings.Contains(bounded, "private-secret") || len(bounded) > 8192 {
		t.Fatal(bounded, err)
	}
	if files, _ := filepath.Glob("artifacts/tool-results/*"); len(files) > 0 {
		t.Fatal("decrypted secret spilled")
	}
	if !strings.Contains(bounded, "intel-id") || !strings.Contains(bounded, "next_offset") {
		t.Fatal("missing retrieval or paging reference", bounded)
	}
	if direct, err := budgetToolText("intel_get", string(raw)); err != nil || direct != string(raw) {
		t.Fatal("explicit secret retrieval changed")
	}
}
func TestUIBudgetKeepsImageBlocksAndSnapshotIdentity(t *testing.T) {
	t.Chdir(t.TempDir())
	raw, _ := json.Marshal(map[string]any{"snapshot_id": "snapshot-current", "nodes": []any{map[string]any{"id": "node1", "text": strings.Repeat("页面", 5000)}}, "image": map[string]string{"mimeType": "image/png", "data": "aW1hZ2U="}})
	content, err := uiContent(string(raw))
	if err != nil || len(content) != 2 || content[1]["type"] != "image" || content[1]["data"] != "aW1hZ2U=" || len(content[0]["text"]) > 8192 || !strings.Contains(content[0]["text"], "snapshot-current") {
		t.Fatal(content, err)
	}
}
