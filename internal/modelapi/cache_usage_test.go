package modelapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestReasoningOnlyBudgetExhaustionIsIncompleteNotAnEmptyResponseFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "length", "message": map[string]any{"content": "", "reasoning_content": "reasoning-only fixture"}}}, "usage": map[string]any{"prompt_tokens": 15, "completion_tokens": 32, "completion_tokens_details": map[string]any{"reasoning_tokens": 32}}})
	}))
	defer server.Close()
	response, err := New(Config{BaseURL: server.URL, Format: Chat, Model: "fixture"}).Respond(context.Background(), map[string]any{"input": "Reply OK.", "max_output_tokens": 32})
	if err != nil || response["status"] != "incomplete" || len(array(response["output"])) != 0 || number(object(response["usage"])["total_tokens"]) != 47 {
		t.Fatal(response, err)
	}
}

func TestAdapterPreservesProviderCacheAndReasoningUsage(t *testing.T) {
	for _, test := range []struct {
		name, format                     string
		usage                            map[string]any
		input, cached, output, reasoning int
	}{
		{"chat-details", Chat, map[string]any{"prompt_tokens": 100, "completion_tokens": 20, "prompt_tokens_details": map[string]any{"cached_tokens": 80}, "completion_tokens_details": map[string]any{"reasoning_tokens": 6}}, 100, 80, 20, 6},
		{"chat-cache-hit", Chat, map[string]any{"prompt_tokens": 100, "completion_tokens": 20, "prompt_cache_hit_tokens": 70}, 100, 70, 20, 0},
		{"anthropic", Anthropic, map[string]any{"input_tokens": 10, "cache_read_input_tokens": 70, "cache_creation_input_tokens": 20, "output_tokens": 12}, 100, 70, 12, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := map[string]any{"usage": test.usage}
				if test.format == Chat {
					body["choices"] = []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": "observed"}}}
				} else {
					body["stop_reason"] = "end_turn"
					body["content"] = []any{map[string]any{"type": "text", "text": "observed"}}
				}
				json.NewEncoder(w).Encode(body)
			}))
			defer server.Close()
			response, err := New(Config{BaseURL: server.URL, Model: "local", Format: test.format}).Respond(context.Background(), map[string]any{"input": "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			u := object(response["usage"])
			if number(u["input_tokens"]) != test.input || number(u["output_tokens"]) != test.output || number(u["total_tokens"]) != test.input+test.output || number(object(u["input_tokens_details"])["cached_tokens"]) != test.cached || number(object(u["output_tokens_details"])["reasoning_tokens"]) != test.reasoning {
				t.Fatal(u)
			}
		})
	}
}

func TestDiscoveryOrderKeepsToolsAndHistoryPrefixStable(t *testing.T) {
	definition := func(name string) any {
		return map[string]any{"type": "function", "name": name, "description": "fixed", "parameters": map[string]any{"type": "object"}}
	}
	a, err := tools([]any{definition("z"), definition("a")})
	if err != nil {
		t.Fatal(err)
	}
	b, err := tools([]any{definition("a"), definition("z")})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("tool discovery order changed cacheable prefix")
	}
	c := New(Config{Model: "local"})
	before := []any{map[string]any{"type": "message", "role": "user", "content": "stable task"}, map[string]any{"type": "function_call", "name": "a", "call_id": "call-stable", "arguments": "{}"}, map[string]any{"type": "function_call_output", "call_id": "call-stable", "output": "stable evidence"}}
	r1, e := c.chatRequest(map[string]any{"instructions": "stable policy", "input": before}, a)
	if e != nil {
		t.Fatal(e)
	}
	after := append(append([]any{}, before...), map[string]any{"type": "message", "role": "user", "content": "new observation"})
	r2, e := c.chatRequest(map[string]any{"instructions": "stable policy", "input": after}, b)
	if e != nil {
		t.Fatal(e)
	}
	messages := array(r1["messages"])
	if !reflect.DeepEqual(r1["tools"], r2["tools"]) || !reflect.DeepEqual(messages, array(r2["messages"])[:len(messages)]) {
		t.Fatal("new observation rewrote prior prompt prefix")
	}
}
