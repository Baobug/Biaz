package modelapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnregisteredToolCallPassesThroughForPerCallRecovery(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"ghost-1","function":{"name":"read_file","arguments":"{\"path\":\"task-goal.md\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		if !strings.Contains(body, "ghost-1") || !strings.Contains(body, "unknown tool") {
			t.Error("unknown call history did not survive roundtrip", body)
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"recovered"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	defer server.Close()
	client := New(Config{BaseURL: server.URL, Model: "fixture", Format: Chat})
	request := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "shell", "description": "shell", "parameters": map[string]any{"type": "object"}}}, "input": []any{map[string]any{"type": "message", "role": "user", "content": "fixture"}}}
	response, err := client.Respond(context.Background(), request)
	if err != nil {
		t.Fatal("hallucinated tool name sank the whole response:", err)
	}
	output := array(response["output"])
	if len(output) != 1 || object(output[0])["type"] != "function_call" || object(output[0])["name"] != "read_file" || object(output[0])["call_id"] != "ghost-1" {
		t.Fatal("unregistered call was dropped or renamed", output)
	}
	input := append(array(request["input"]), output...)
	input = append(input, map[string]any{"type": "function_call_output", "call_id": "ghost-1", "output": "unknown tool: read_file"})
	request["input"] = input
	response, err = client.Respond(context.Background(), request)
	if err != nil || Text(response) != "recovered" || calls != 2 {
		t.Fatal("roundtrip after unknown tool failed", response, err, calls)
	}
}
