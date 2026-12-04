package modelapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func catalogFixture() (any, any) {
	base := map[string]any{"type": "function", "name": "base", "parameters": map[string]any{"type": "object"}}
	extra := map[string]any{"type": "namespace", "name": "team", "tools": []any{
		map[string]any{"type": "function", "name": "inspect", "parameters": map[string]any{"type": "object"}},
		map[string]any{"type": "custom", "name": "edit", "description": "synthetic custom tool"},
	}}
	return base, extra
}

func TestAdditionalToolsRoundTripAcrossProtocols(t *testing.T) {
	for _, format := range []string{Chat, Anthropic} {
		t.Run(format, func(t *testing.T) {
			base, extra := catalogFixture()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["model"] != "configured-glm" || len(array(body["tools"])) != 3 {
					t.Error("model or additional catalog lost", body["model"], body["tools"])
				}
				if calls.Add(1) == 1 {
					if format == Chat {
						io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"inspect-1","function":{"name":"team__inspect","arguments":"{}"}},{"id":"edit-1","function":{"name":"team__edit","arguments":"{\"input\":\"synthetic patch\"}"}}]}}]}`)
					} else {
						io.WriteString(w, `{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"inspect-1","name":"team__inspect","input":{}},{"type":"tool_use","id":"edit-1","name":"team__edit","input":{"input":"synthetic patch"}}]}`)
					}
					return
				}
				raw, _ := json.Marshal(body["messages"])
				if !strings.Contains(string(raw), "inspect-1") || !strings.Contains(string(raw), "edit-1") || !strings.Contains(string(raw), "synthetic result") {
					t.Error("additional tool history did not survive roundtrip", string(raw))
				}
				if format == Chat {
					io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"finished"}}]}`)
				} else {
					io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":"finished"}]}`)
				}
			}))
			defer server.Close()
			client := New(Config{BaseURL: server.URL, Model: "configured-glm", Format: format})
			request := map[string]any{"model": "gpt-6.1-sol", "tools": []any{base}, "input": []any{
				map[string]any{"type": "additional_tools", "role": "developer", "tools": []any{base, extra}},
				map[string]any{"type": "message", "role": "user", "content": "fixture task"},
			}}
			before, _ := json.Marshal(request)
			response, err := client.Respond(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			after, _ := json.Marshal(request)
			if string(before) != string(after) {
				t.Fatal("adapter rewrote the caller's history")
			}
			output := array(response["output"])
			if len(output) != 2 || object(output[0])["name"] != "inspect" || object(output[0])["namespace"] != "team" || object(output[1])["type"] != "custom_tool_call" || object(output[1])["input"] != "synthetic patch" {
				t.Fatal("additional tool identity lost", output)
			}
			input := append(array(request["input"]), output...)
			input = append(input,
				map[string]any{"type": "function_call_output", "call_id": "inspect-1", "output": "synthetic result"},
				map[string]any{"type": "custom_tool_call_output", "call_id": "edit-1", "output": "synthetic result"})
			request["input"] = input
			response, err = client.Respond(context.Background(), request)
			if err != nil || Text(response) != "finished" || calls.Load() != 2 {
				t.Fatal(response, err, calls.Load())
			}
		})
	}
}

func TestAdditionalToolCatalogRejectsInvalidOrConflictingDefinitions(t *testing.T) {
	base, _ := catalogFixture()
	for _, test := range []struct {
		name, role string
		values     any
	}{
		{"untrusted-role", "user", []any{base}},
		{"missing-role", "", []any{base}},
		{"missing-tools", "developer", nil},
		{"non-array-tools", "developer", map[string]any{}},
		{"changed-schema", "developer", []any{map[string]any{"type": "function", "name": "base", "parameters": map[string]any{"type": "string"}}}},
		{"alias-collision", "developer", []any{map[string]any{"type": "namespace", "name": "te.am", "tools": []any{map[string]any{"type": "function", "name": "inspect"}}}, map[string]any{"type": "namespace", "name": "te_am", "tools": []any{map[string]any{"type": "function", "name": "inspect"}}}}},
		{"unsupported-tool", "developer", []any{map[string]any{"type": "computer"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
			defer server.Close()
			request := map[string]any{"tools": []any{base}, "input": []any{map[string]any{"type": "additional_tools", "role": test.role, "tools": test.values}}}
			_, err := New(Config{BaseURL: server.URL, Format: Chat}).Respond(context.Background(), request)
			if err == nil || calls.Load() != 0 {
				t.Fatal("invalid catalog reached upstream", err, calls.Load())
			}
		})
	}
}

func TestAdditionalToolsDeduplicateWithoutChangingCacheableCatalog(t *testing.T) {
	base, extra := catalogFixture()
	inline := func(values ...any) any {
		return map[string]any{"type": "additional_tools", "role": "developer", "tools": values}
	}
	one, err := requestTools(map[string]any{"input": []any{inline(base, extra)}})
	if err != nil {
		t.Fatal(err)
	}
	two, err := requestTools(map[string]any{"tools": []any{base}, "input": []any{inline(extra, base), inline(extra)}})
	if err != nil || !reflect.DeepEqual(one, two) || len(two) != 3 {
		t.Fatal("equivalent inline discovery reordered/duplicated tools", one, two, err)
	}
}

func TestCompactionPreservesAdditionalToolsAcrossClientRestart(t *testing.T) {
	_, extra := catalogFixture()
	inline := map[string]any{"type": "additional_tools", "role": "developer", "tools": []any{extra}}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if calls.Add(1) == 1 {
			raw, _ := json.Marshal(body)
			if len(array(body["tools"])) != 0 || strings.Contains(string(raw), "synthetic custom tool") {
				t.Error("compaction unnecessarily sent executable schemas to summarizer")
			}
			io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"synthetic summary"}}]}`)
		} else {
			if len(array(body["tools"])) != 2 {
				t.Error("compaction dropped additional tools")
			}
			io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"after-compact","function":{"name":"team__inspect","arguments":"{}"}}]}}]}`)
		}
	}))
	defer server.Close()
	config := Config{BaseURL: server.URL, Model: "fixture", Format: Chat, CompactionKey: []byte(strings.Repeat("k", 32))}
	compact, err := New(config).Compact(context.Background(), map[string]any{"input": []any{inline, map[string]any{"type": "message", "role": "user", "content": "history"}}})
	if err != nil {
		t.Fatal(err)
	}
	output := array(compact["output"])
	if len(output) != 2 || !reflect.DeepEqual(output[0], inline) {
		t.Fatal("trusted catalog not preserved", compact)
	}
	response, err := New(config).Respond(context.Background(), map[string]any{"input": output})
	if err != nil || object(array(response["output"])[0])["namespace"] != "team" || calls.Load() != 2 {
		t.Fatal(response, err, calls.Load())
	}
}
