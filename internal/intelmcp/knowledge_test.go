package intelmcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKnowledgeToolsUseAuthenticatedReadOnlyRuntimeEndpoints(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer knowledge-test" {
			t.Error("missing auth")
		}
		paths = append(paths, r.URL.Path)
		json.NewEncoder(w).Encode(map[string]bool{"read_only": true})
	}))
	defer server.Close()
	t.Setenv("BAIZ2_INTEL_URL", server.URL)
	t.Setenv("BAIZ2_INTEL_TOKEN", "knowledge-test")
	var output bytes.Buffer
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"knowledge_list","arguments":{"query":"组件","limit":5}}}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"knowledge_get","arguments":{"id":"reference"}}}`
	if e := Serve(strings.NewReader(input), &output); e != nil {
		t.Fatal(e)
	}
	if strings.Join(paths, ",") != "/api/internal/knowledge/list,/api/internal/knowledge/get" || strings.Contains(output.String(), `"isError":true`) {
		t.Fatal(paths, output.String())
	}
}
