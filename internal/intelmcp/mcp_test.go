package intelmcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestUIImagesAreSeparateFromTextAndForwardToScopedRoutes(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "observe") {
			io.WriteString(w, `{"snapshot_id":"s","nodes":[],"image":{"mimeType":"image/jpeg","data":"c3ludGhldGljLWltYWdl"}}`)
		} else {
			io.WriteString(w, `{"operation":{"status":"completed"},"observation":{"snapshot_id":"after","image":{"mimeType":"image/jpeg","data":"c3ludGhldGljLWltYWdl"}}}`)
		}
	}))
	defer server.Close()
	t.Setenv("BAIZ2_INTEL_URL", server.URL)
	t.Setenv("BAIZ2_INTEL_TOKEN", "local-fixture")
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"device_ui_observe","arguments":{"include_image":true}}}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"device_ui_action","arguments":{"request_id":"one","action":"tap","snapshot_id":"s","node_id":"n0"}}}` + "\n"
	var output bytes.Buffer
	if err := Serve(strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var frame struct {
			Result struct {
				Content []map[string]string `json:"content"`
				IsError bool                `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Result.IsError || len(frame.Result.Content) != 2 || frame.Result.Content[1]["type"] != "image" || strings.Contains(frame.Result.Content[0]["text"], "c3ludGhldGljLWltYWdl") {
			t.Fatal("image became text", frame)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(paths, ",") != "/api/internal/device-ui/observe,/api/internal/device-ui/action" {
		t.Fatal(paths)
	}
}

func TestServeJSONRPCAndForwarding(t *testing.T) {
	var mu sync.Mutex
	paths, auths := []string{}, []string{}
	bodies := []map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		if body["value"] == "expired" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":"情报会话不存在或已结束"}`)
			return
		}
		mu.Lock()
		paths = append(paths, r.URL.Path)
		auths = append(auths, r.Header.Get("Authorization"))
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"item":{"value":"••••••••"},"duplicate":false,"remaining":99}`)
	}))
	defer server.Close()
	t.Setenv("BAIZ2_INTEL_URL", server.URL+"/")
	t.Setenv("BAIZ2_INTEL_TOKEN", "synthetic-intel-token")

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"intel_add","arguments":{"type":"secret","value":"synthetic-value","source":"test"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"intel_list","arguments":{"limit":5}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"intel_add","arguments":{"type":"secret","value":"expired"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"ping"}`,
		`not json`,
		``,
	}, "\n")
	var out bytes.Buffer
	if e := Serve(strings.NewReader(input), &out); e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 8 {
		t.Fatalf("unexpected frame count %d:\n%s", len(lines), out.String())
	}
	type reply struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	var replies []reply
	for _, line := range lines {
		var v reply
		if e := json.Unmarshal([]byte(line), &v); e != nil {
			t.Fatalf("bad frame %q: %v", line, e)
		}
		replies = append(replies, v)
	}
	for i, want := range []string{"1", "2", "3", "4", "5", "6", "7", "null"} {
		if string(replies[i].ID) != want {
			t.Fatalf("frame %d id %s want %s", i, replies[i].ID, want)
		}
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	json.Unmarshal(replies[0].Result, &init)
	if init.ProtocolVersion != "2025-06-18" {
		t.Fatal("protocol version not negotiated", init)
	}
	var tools struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	json.Unmarshal(replies[1].Result, &tools)
	if len(tools.Tools) != 43 || tools.Tools[0].Name != "intel_list" || tools.Tools[1].Name != "intel_submit" || tools.Tools[2].Name != "intel_evaluate" {
		t.Fatal("tools mismatch", tools)
	}
	for _, index := range []int{2, 3} {
		var tool struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		}
		json.Unmarshal(replies[index].Result, &tool)
		if tool.IsError || !strings.Contains(tool.Content[0].Text, "remaining") {
			t.Fatalf("tool call failed: %+v", tool)
		}
	}
	if replies[4].Error == nil || replies[4].Error.Code != -32602 {
		t.Fatal("unknown tool not rejected")
	}
	var failed struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	json.Unmarshal(replies[5].Result, &failed)
	if !failed.IsError || !strings.Contains(failed.Content[0].Text, "情报会话不存在") {
		t.Fatalf("backend error not propagated: %+v", failed)
	}
	if replies[7].Error == nil || replies[7].Error.Code != -32700 {
		t.Fatal("parse error not returned")
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(paths, ",") != "/api/internal/intel/add,/api/internal/intel/list" {
		t.Fatal("wrong forwarding paths", paths)
	}
	for _, auth := range auths {
		if auth != "Bearer synthetic-intel-token" {
			t.Fatal("bearer token not forwarded", auth)
		}
	}
	if bodies[0]["type"] != "secret" || bodies[0]["value"] != "synthetic-value" || bodies[0]["source"] != "test" || bodies[1]["limit"] != float64(5) {
		t.Fatalf("arguments not forwarded: %+v", bodies)
	}
}

func TestServeRequiresEnvironment(t *testing.T) {
	t.Setenv("BAIZ2_INTEL_URL", "")
	t.Setenv("BAIZ2_INTEL_TOKEN", "")
	if e := Serve(strings.NewReader(""), io.Discard); e == nil {
		t.Fatal("missing environment accepted")
	}
}
