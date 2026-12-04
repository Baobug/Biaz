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

func TestSharedTaskToolsForwardScopesAndReadOnlyRequests(t *testing.T) {
	paths := []string{}
	payloads := []map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer shared-test" {
			t.Error("missing session auth")
		}
		paths = append(paths, r.URL.Path)
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		payloads = append(payloads, body)
		json.NewEncoder(w).Encode(map[string]bool{"read_only": true})
	}))
	defer server.Close()
	t.Setenv("BAIZ2_INTEL_URL", server.URL)
	t.Setenv("BAIZ2_INTEL_TOKEN", "shared-test")
	var input, output bytes.Buffer
	for i, tool := range []struct {
		name string
		args any
	}{{"traffic_list", map[string]any{"view": "plaintext", "query": "orders"}}, {"traffic_get", map[string]any{"id": "flow", "offset": 256, "limit": 512}}, {"knowledge_guide", map[string]any{}}, {"device_https_verify", map[string]any{}}, {"intel_list", map[string]any{"scope": "project", "query": "sdk", "offset": 10, "limit": 20}}, {"intel_guide", map[string]any{"scope": "task"}}} {
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "tools/call", "params": map[string]any{"name": tool.name, "arguments": tool.args}})
		input.Write(raw)
		input.WriteByte('\n')
	}
	if e := Serve(&input, &output); e != nil {
		t.Fatal(e)
	}
	if strings.Join(paths, ",") != "/api/internal/traffic/list,/api/internal/traffic/get,/api/internal/knowledge/guide,/api/internal/work/device_https_verify,/api/internal/intel/list,/api/internal/intel/guide" || strings.Contains(output.String(), `"isError":true`) {
		t.Fatal(paths, output.String())
	}
	if payloads[4]["scope"] != "project" || payloads[4]["query"] != "sdk" || payloads[4]["offset"] != float64(10) {
		t.Fatal("project intelligence options lost", payloads[4])
	}
	for _, tool := range tools() {
		name := tool["name"].(string)
		if strings.HasPrefix(name, "knowledge_") && name != "knowledge_list" && name != "knowledge_get" && name != "knowledge_guide" {
			t.Fatal("runtime exposes knowledge write tool", name)
		}
	}
}

func TestReplayAndReportToolsAreMutatingAndSessionBound(t *testing.T) {
	paths := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer replay-test" {
			t.Error("session auth missing")
		}
		paths = append(paths, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/replay") {
			w.WriteHeader(http.StatusCreated)
		}
		io.WriteString(w, `{"saved":true}`)
	}))
	defer server.Close()
	t.Setenv("BAIZ2_INTEL_URL", server.URL)
	t.Setenv("BAIZ2_INTEL_TOKEN", "replay-test")
	for _, tool := range flowTools() {
		if tool["name"] == "traffic_replay" || tool["name"] == "traffic_attach" {
			if tool["annotations"].(map[string]any)["readOnlyHint"] != false {
				t.Fatal("mutating tool mislabeled")
			}
		}
	}
	var input, output bytes.Buffer
	input.WriteString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"traffic_replay","arguments":{"id":"flow","body_base64":"e30="}}}` + "\n")
	input.WriteString(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"traffic_attach","arguments":{"id":"flow","note":"baseline"}}}` + "\n")
	if err := Serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	if strings.Join(paths, ",") != "/api/internal/traffic/replay,/api/internal/traffic/attach" || strings.Contains(output.String(), `"isError":true`) {
		t.Fatal(paths, output.String())
	}
}
