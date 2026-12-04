package intelmcp

import "testing"

func TestAppSurfaceSchemaIsAvailableToEveryIntelSubmission(t *testing.T) {
	for _, tool := range toolsWithAudit(false) {
		if tool["name"] != "intel_submit" {
			continue
		}
		schema := tool["inputSchema"].(map[string]any)
		p := schema["properties"].(map[string]any)
		items := p["observations"].(map[string]any)["items"].(map[string]any)
		props := items["properties"].(map[string]any)
		details := props["details"].(map[string]any)["properties"].(map[string]any)
		surface := details["app_surface"].(map[string]any)["properties"].(map[string]any)
		for _, field := range []string{"permission", "grant_state", "bridge", "signature", "filter", "inputs", "outputs", "related_intel_ids"} {
			if surface[field] == nil {
				t.Fatal("missing submitted App surface field", field)
			}
		}
		return
	}
	t.Fatal("intel_submit schema missing")
}
