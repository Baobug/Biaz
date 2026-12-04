package intelmcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResearchMetadataAndReadOnlyEvaluationForwarding(t *testing.T) {
	paths := []string{}
	payloads := []map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		paths = append(paths, r.URL.Path)
		payloads = append(payloads, payload)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"simulated":true,"deliverable":false}`)
	}))
	defer server.Close()
	t.Setenv("BAIZ2_INTEL_URL", server.URL)
	t.Setenv("BAIZ2_INTEL_TOKEN", "synthetic")
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"intel_add","arguments":{"type":"note","value":"legal ability","details":{"discovery_location":"Api.java:42","purpose":"HTTP client","value_level":"medium"},"research":{"kind":"weak_signal","truth":"unknown","source_severity":"P4","facts":[]}}}}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"intel_evaluate","arguments":{"conversion_ids":["rule-a","rule-b"],"project_id":"cannot-override"}}}`
	var out bytes.Buffer
	if err := Serve(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Join(paths, ",") != "/api/internal/intel/add,/api/internal/intel/evaluate" {
		t.Fatal(paths)
	}
	metadata, ok := payloads[0]["research"].(map[string]any)
	if !ok || metadata["truth"] != "unknown" || metadata["source_severity"] != "P4" {
		t.Fatal("nested research was lost", payloads[0])
	}
	details, ok := payloads[0]["details"].(map[string]any)
	if !ok || details["discovery_location"] != "Api.java:42" || details["value_level"] != "medium" {
		t.Fatal("detailed evidence forwarding lost", payloads[0])
	}
	if _, ok := payloads[1]["project_id"]; ok {
		t.Fatal("MCP evaluation overrode task scope")
	}
	ids := payloads[1]["conversion_ids"].([]any)
	if len(ids) != 2 || ids[0] != "rule-a" {
		t.Fatal("plan order lost")
	}
	list := tools()
	schema := list[1]["inputSchema"].(map[string]any)
	if schema["$defs"] == nil || schema["properties"].(map[string]any)["observations"] == nil {
		t.Fatal("typed research schema missing")
	}
}
