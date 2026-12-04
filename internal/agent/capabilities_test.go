package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
	"baiz/internal/storage"
)

func TestRootChildAndGrandchildShareAndExecuteCompleteCatalog(t *testing.T) {
	shellCommand := "printf synthetic-shell-ok"
	idleTimeout, progressInterval := 300*time.Millisecond, 25*time.Millisecond
	if runtime.GOOS == "windows" {
		shellCommand = "Write-Output synthetic-shell-ok"
		// A cold PowerShell process can take several seconds under -race on CI.
		idleTimeout, progressInterval = 10*time.Second, 125*time.Millisecond
	}
	var hostCalls, externalCalls, approvals, commands atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer task-token" {
			t.Error("task token not inherited")
		}
		if r.URL.Path != "/api/internal/work/device_status" {
			t.Errorf("unexpected host tool %s", r.URL.Path)
		}
		hostCalls.Add(1)
		json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
	}))
	defer host.Close()
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mcp-token" {
			t.Error("MCP authorization not inherited")
		}
		var req struct {
			ID     any
			Method string
			Params json.RawMessage
		}
		json.NewDecoder(r.Body).Decode(&req)
		result := any(map[string]any{})
		switch req.Method {
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "synthetic MCP", "inputSchema": tool.Object(map[string]any{"who": tool.String()}, "who")}}}
		case "tools/call":
			externalCalls.Add(1)
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "external MCP executed"}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer external.Close()
	var mu sync.Mutex
	steps := map[string]int{}
	catalogs := map[string][]string{}
	model := modelFunc(func(ctx context.Context, r contract.Request, delta func(string) error) (contract.Response, error) {
		key := r.Messages[0].Text
		mu.Lock()
		step := steps[key]
		steps[key]++
		names := []string{}
		for _, def := range r.Tools {
			names = append(names, def.Name)
		}
		sort.Strings(names)
		for _, required := range []string{"read", "write", "edit", "apply_patch", "glob", "grep", "read_image", "web_search", "web_fetch", "current_time"} {
			if !slices.Contains(names, required) {
				t.Errorf("%s missing base tool %s", key, required)
			}
		}
		catalogs[key] = names
		mu.Unlock()
		for _, msg := range r.Messages {
			if msg.Role == "tool" && strings.Contains(msg.Text, "unknown tool") {
				t.Error("tool hidden in descendant", key, msg.Text)
			}
		}
		if step < 3 {
			raw, _ := json.Marshal(map[string]any{"limit": 50, "offset": step * 50})
			return contract.Response{Calls: []contract.Call{{ID: fmt.Sprintf("search_%s_%d", key, step), Name: "tool_search", Arguments: raw}}}, nil
		}
		if step == 3 {
			args, _ := json.Marshal(map[string]string{"who": key})
			calls := []contract.Call{
				{ID: "skill_" + key, Name: "skill_read", Arguments: json.RawMessage(`{"id":"large"}`)},
				{ID: "read_" + key, Name: "workspace_read", Arguments: json.RawMessage(`{"path":"input.txt"}`)},
				{ID: "mcp_" + key, Name: "fixture__echo", Arguments: args},
				{ID: "device_" + key, Name: "baiz_intel__device_status", Arguments: json.RawMessage(`{}`)},
				{ID: "shell_" + key, Name: "shell", Arguments: json.RawMessage(fmt.Sprintf(`{"command":%q,"max_output_tokens":2000}`, shellCommand))},
			}
			write, _ := json.Marshal(map[string]string{"path": key + ".txt", "content": "inherited workspace access"})
			calls = append(calls, contract.Call{ID: "write_" + key, Name: "workspace_write", Arguments: write})
			if key != "leaf" {
				child := "child"
				if key == "child" {
					child = "leaf"
				}
				spawn, _ := json.Marshal(map[string]any{"role": "worker", "prompt": child, "fork_context": false})
				calls = append(calls, contract.Call{ID: "spawn_" + key, Name: "agent_spawn", Arguments: spawn})
			}
			return contract.Response{Calls: calls}, nil
		}
		if key == "leaf" {
			// A waiting ancestor must not expire while a descendant is making progress.
			// Span a full idle window plus two watchdog checks at any tick rate.
			until := time.Now().Add(idleTimeout + idleTimeout/2)
			for time.Now().Before(until) {
				select {
				case <-ctx.Done():
					return contract.Response{}, ctx.Err()
				case <-time.After(progressInterval):
					if err := delta("progress"); err != nil {
						return contract.Response{}, err
					}
				}
			}
		}
		return contract.Response{Text: key + " done"}, nil
	})
	s := testSpec(t, model)
	s.Prompt = "root"
	s.TaskID = "capability-task"
	s.MaxDepth = -1
	s.ContextWindow = 1 << 20
	s.IdleTimeout = idleTimeout
	s.Roles = []Role{{ID: "worker", Name: "Worker", Instructions: "shared worker rules"}}
	s.Servers = []MCPServer{{ID: "fixture", Transport: "http", URL: external.URL, Token: "mcp-token"}, {ID: "baiz_intel", Transport: "inprocess", URL: host.URL, Token: "task-token"}}
	if err := os.MkdirAll(filepath.Join(s.Workspace, ".agents/skills/large"), 0700); err != nil {
		t.Fatal(err)
	}
	large := strings.Repeat("large skill instructions\n", 4000)
	os.WriteFile(filepath.Join(s.Workspace, ".agents/skills/large/SKILL.md"), []byte(large), 0600)
	os.WriteFile(filepath.Join(s.Workspace, "input.txt"), []byte("shared sample"), 0600)
	ctx, cancel := context.WithTimeout(context.Background(), max(10*time.Second, 6*idleTimeout))
	defer cancel()
	if out, err := Run(ctx, s, Callbacks{
		Approve: func(request ApprovalRequest) (ApprovalDecision, error) {
			approvals.Add(1)
			return ApprovalDecision{Allow: true, Reason: "synthetic task policy permits this command"}, nil
		},
		Command: func(observation CommandObservation) error {
			commands.Add(1)
			if !strings.Contains(observation.Output, "synthetic-shell-ok") {
				t.Error("inherited shell did not execute")
			}
			return nil
		},
	}); err != nil || out != "root done" {
		t.Fatal(out, err)
	}
	if approvals.Load() != 3 || commands.Load() != 3 {
		t.Fatal("task policy or shell observation not inherited", approvals.Load(), commands.Load())
	}
	if hostCalls.Load() != 3 || externalCalls.Load() != 3 {
		t.Fatal("a generation could not execute shared tools", hostCalls.Load(), externalCalls.Load())
	}
	for _, key := range []string{"root", "child", "leaf"} {
		if !reflect.DeepEqual(catalogs["root"], catalogs[key]) {
			t.Fatal("role-specific tool filtering", key, catalogs)
		}
		if _, err := os.Stat(filepath.Join(s.Workspace, key+".txt")); err != nil {
			t.Fatal("descendant file tools failed", key, err)
		}
	}
	for _, required := range []string{"agent_spawn", "agent_resume", "agent_wait", "agent_stop", "agent_send", "agent_list", "skill_read", "shell", "baiz_intel__skill_load", "baiz_intel__intel_submit", "baiz_intel__device_ui_action", "baiz_intel__traffic_replay", "baiz_intel__decompile_start", "baiz_intel__probe_server_start", "baiz_intel__validation_record", "baiz_intel__knowledge_get"} {
		if !containsTool(catalogs["root"], required) {
			t.Fatal("task capability missing", required)
		}
	}
	files, _ := filepath.Glob(filepath.Join(s.Workspace, "artifacts/tool-results/*skill*.txt"))
	if len(files) != 3 {
		t.Fatal("large skills were rejected instead of fully archived", len(files))
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil || string(raw) != large {
			t.Fatal("skill content lost", err)
		}
	}
	t.Logf("%d identical tools across root/child/grandchild; shared Shell, files, large Skill and MCP calls executed", len(catalogs["root"]))
	db, err := storage.Open(s.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sessions, err := db.ListForTask(s.TaskID)
	if err != nil || len(sessions) != 3 {
		t.Fatal(sessions, err)
	}
	for _, session := range sessions {
		events, err := db.Events(session.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, event := range events {
			if event.Kind == "tools.ready" {
				found = true
				var data struct {
					Tools   []string
					Sources map[string]toolSource `json:"tool_sources"`
				}
				json.Unmarshal(event.Data, &data)
				if !reflect.DeepEqual(data.Tools, catalogs["root"]) {
					t.Fatal("catalog evidence mismatch", session.ID)
				}
				if data.Sources["fixture__echo"].Tool != "echo" || data.Sources["baiz_intel__device_status"].Server != "baiz_intel" {
					t.Fatal("tool origin mapping lost")
				}
			}
		}
		if !found {
			t.Fatal("session has no actual capability catalog", session.ID)
		}
	}
}
func containsTool(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func TestOptionalUnavailableMCPIsReportedWithoutRemovingOtherTools(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any
			Method string
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "tools/list" {
			http.Error(w, "unavailable", 503)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
	}))
	defer server.Close()
	s := testSpec(t, modelFunc(func(_ context.Context, r contract.Request, _ func(string) error) (contract.Response, error) {
		names := []string{}
		for _, def := range r.Tools {
			names = append(names, def.Name)
		}
		if !containsTool(names, "workspace_read") || !containsTool(names, "skill_read") {
			t.Error("unavailable optional MCP removed unrelated capabilities")
		}
		raw, _ := json.Marshal(r.Messages)
		if !strings.Contains(string(raw), "offline") || !strings.Contains(string(raw), "暂不可用") {
			t.Error("missing explicit availability report")
		}
		return contract.Response{Text: "available tools preserved"}, nil
	}))
	s.Servers = []MCPServer{{ID: "offline", Transport: "http", URL: server.URL, Optional: true}}
	if _, err := Run(context.Background(), s, Callbacks{}); err != nil {
		t.Fatal(err)
	}
}
