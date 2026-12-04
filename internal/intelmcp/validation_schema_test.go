package intelmcp

import (
	"slices"
	"strings"
	"testing"
)

func TestValidationEvidencePathsAreDiscoverable(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range toolsWithAudit(false) {
		name := tool["name"].(string)
		props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		switch name {
		case "validation_record":
			proofSchema := props["proof"].(map[string]any)
			proof := proofSchema["properties"].(map[string]any)
			for _, field := range []string{"kind", "probe_id", "case_id", "delivery_evidence_id", "request_evidence_id", "confirmation_evidence_ids", "received_value", "confirmation_value"} {
				if proof[field] == nil {
					t.Fatal("custom proof field unavailable to agent", field)
				}
			}
			if slices.Contains(proofSchema["required"].([]string), "confirmation_evidence_ids") || !strings.Contains(tool["description"].(string), "unverified") {
				t.Fatal("agent cannot submit a partial observation without confirmation")
			}
		case "probe_server_start":
			cases := props["cases"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
			if cases["required"] == nil {
				t.Fatal("required control field unavailable")
			}
		case "hypothesis_submit":
			hypothesis := props["hypothesis"].(map[string]any)["properties"].(map[string]any)
			if hypothesis["gate_rule"] == nil {
				t.Fatal("structured gate unavailable")
			}
		default:
			continue
		}
		seen[name] = true
	}
	if len(seen) != 3 {
		t.Fatal("missing validation capability", seen)
	}
}
