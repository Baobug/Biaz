package intelmcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecoveryFetchAndManagedAuditCapabilities(t *testing.T) {
	paths := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer synthetic-session" {
			t.Error("missing scoped authentication")
		}
		json.NewEncoder(w).Encode(map[string]any{"value": "original-value"})
	}))
	defer server.Close()
	t.Setenv("BAIZ2_INTEL_URL", server.URL)
	t.Setenv("BAIZ2_INTEL_TOKEN", "synthetic-session")
	t.Setenv("BAIZ2_GUARD_AUDITOR_ENABLED", "0")
	for _, tool := range tools() {
		if tool["name"] == "guard_audit_review" {
			t.Fatal("disabled auditor exposed")
		}
	}
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"guard_audit_review","arguments":{}}}`
	var out bytes.Buffer
	if err := Serve(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 0 || !strings.Contains(out.String(), `"isError":true`) {
		t.Fatal("disabled auditor invoked backend", out.String(), paths)
	}
	t.Setenv("BAIZ2_GUARD_AUDITOR_ENABLED", "1")
	if len(tools()) != 44 {
		t.Fatal("missing recovery/audit tools")
	}
	input = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"intel_get","arguments":{"id":"reference"}}}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"guard_audit_review","arguments":{ }}}`
	out.Reset()
	if err := Serve(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Join(paths, ",") != "/api/internal/intel/get,/api/internal/guard/review" {
		t.Fatal(paths)
	}
}
