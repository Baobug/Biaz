package platform

import (
	"baiz/internal/agent"
	"baiz/internal/modelapi"
	"baiz/internal/provider"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func runNativeGUIFixture(t *testing.T, rt *RuntimeIntegration, mux *http.ServeMux, d *runtimeDevice, token string) {
	api := httptest.NewServer(mux)
	defer api.Close()
	var calls atomic.Int32
	lastObservation := func(body map[string]any) map[string]any {
		t.Helper()
		messages, _ := body["messages"].([]any)
		for i := len(messages) - 1; i >= 0; i-- {
			message, _ := messages[i].(map[string]any)
			if message["role"] != "tool" {
				continue
			}
			text, _ := message["content"].(string)
			for pos, ch := range text {
				if ch != '{' {
					continue
				}
				var result map[string]any
				if json.NewDecoder(strings.NewReader(text[pos:])).Decode(&result) != nil {
					continue
				}
				if result["snapshot_id"] != nil {
					return result
				}
				if observation, ok := result["observation"].(map[string]any); ok {
					return observation
				}
			}
		}
		t.Error("native tool observation missing")
		return map[string]any{}
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		n := calls.Add(1)
		name := "device_ui_observe"
		args := map[string]any{"limit": 80}
		if n > 1 {
			observation := lastObservation(body)
			if n == 4 {
				raw, _ := json.Marshal(observation)
				if !strings.Contains(string(raw), "已收到：本机Agent中文验证") {
					t.Error("native UI changes not observed")
				}
				io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"LOCAL_GUI_AGENT_OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
				return
			}
			name = "device_ui_action"
			description := "ui_test_input"
			action := "input"
			if n == 3 {
				description = "ui_test_confirm"
				action = "tap"
			}
			nodeID := ""
			if nodes, ok := observation["nodes"].([]any); ok {
				for _, raw := range nodes {
					node, _ := raw.(map[string]any)
					if node["description"] == description {
						nodeID, _ = node["id"].(string)
					}
				}
			}
			if nodeID == "" {
				t.Error("native fixture node missing", description)
			}
			args = map[string]any{"request_id": fmt.Sprint("native-", n), "action": action, "snapshot_id": observation["snapshot_id"], "node_id": nodeID}
			if n == 2 {
				args["text"] = "本机Agent中文验证"
			}
		}
		alias := ""
		tools, _ := body["tools"].([]any)
		for _, raw := range tools {
			definition, _ := raw.(map[string]any)
			function, _ := definition["function"].(map[string]any)
			candidate, _ := function["name"].(string)
			if strings.HasSuffix(candidate, name) {
				alias = candidate
			}
		}
		if alias == "" {
			t.Error("native MCP GUI tool not advertised", name)
		}
		arguments, _ := json.Marshal(args)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": fmt.Sprint("gui-", n), "type": "function", "function": map[string]any{"name": alias, "arguments": string(arguments)}}}}}}, "usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1}})
	}))
	defer model.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
	defer cancel()

	workspace, err := rt.store.taskDirectory(d.t)
	if err != nil {
		t.Fatal(err)
	}
	output, err := agent.Run(ctx, agent.Spec{Workspace: workspace, Provider: provider.New(modelapi.Config{BaseURL: model.URL, Model: "synthetic", Format: modelapi.Chat}), Prompt: "Observe the local synthetic fixture, input supplied text, confirm, finish.", Servers: []agent.MCPServer{{ID: "baiz_intel", Transport: "inprocess", URL: api.URL, Token: token}}, ContextWindow: 128000, MaxOutput: 1000}, agent.Callbacks{})
	if err != nil || !strings.Contains(output, "LOCAL_GUI_AGENT_OK") || calls.Load() != 4 {
		t.Fatalf("native GUI failed: %v %s", err, output)
	}
}
