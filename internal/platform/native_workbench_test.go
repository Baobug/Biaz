package platform

import (
	"baiz/internal/agent"
	"baiz/internal/modelapi"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeWorkbenchDirectProviderAndScopedTool(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "")
	defer rt.Close()
	mux := http.NewServeMux()
	host := httptest.NewUnstartedServer(mux)
	rt.RegisterIntelRoutes(mux, host.Listener.Addr().String())
	host.Start()
	defer host.Close()
	token, session := rt.issueIntelSession(task.ProjectID, task.ID, "queue", "run", newSecretSet())
	defer rt.revokeIntelSession(session)
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input map[string]any
		json.NewDecoder(r.Body).Decode(&input)
		w.Header().Set("Content-Type", "application/json")
		n := calls.Add(1)
		if n == 1 {
			raw, _ := json.Marshal(input)
			if !strings.Contains(string(raw), "tool_search") || strings.Contains(string(raw), `"name":"baiz_intel__intel_list"`) {
				t.Error("deferred tool definitions not withheld")
			}
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"tool_calls": []any{map[string]any{"id": "discover", "type": "function", "function": map[string]any{"name": "tool_search", "arguments": `{"names":["baiz_intel__intel_list"]}`}}}}}}})
			return
		}
		if n == 2 {
			raw, _ := json.Marshal(input)
			if !strings.Contains(string(raw), "baiz_intel__intel_list") {
				t.Error("native tools missing")
			}
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"tool_calls": []any{map[string]any{"id": "call_intel", "type": "function", "function": map[string]any{"name": "baiz_intel__intel_list", "arguments": "{}"}}}}}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 2}})
			return
		}
		raw, _ := json.Marshal(input)
		if !strings.Contains(string(raw), "remaining") {
			t.Errorf("task tool result not fed back: %s", raw)
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": "NATIVE_WORKBENCH_OK"}}}, "usage": map[string]int{"prompt_tokens": 20, "completion_tokens": 3}})
	}))
	defer model.Close()
	spec, _, err := rt.prepareWithTraffic(task, "backend", token, session, nil, modelapi.Config{BaseURL: model.URL, Model: "synthetic", Format: modelapi.Chat})
	if err != nil {
		t.Fatal(err)
	}
	spec.Prompt = "查询当前任务情报"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	audit := newTaskGuard(ctx, rt, task, QueueEntry{ID: "queue", Module: "backend"}, "run", spec.Workspace, newSecretSet(), nil)
	out, err := agent.Run(ctx, spec, agent.Callbacks{BeforeTool: audit.beforeTool})
	if err != nil || out != "NATIVE_WORKBENCH_OK" || calls.Load() != 3 {
		t.Fatal(out, err, calls.Load())
	}
	for _, v := range spec.Env {
		if strings.Contains(v, token) {
			t.Fatal("host token leaked to shell environment")
		}
	}
}
