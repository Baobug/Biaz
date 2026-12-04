package provider

import (
	"baiz/internal/agent/contract"
	"baiz/internal/modelapi"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderStreamingProtocols(t *testing.T) {
	for _, format := range []string{modelapi.Chat, modelapi.Anthropic, modelapi.Responses} {
		t.Run(format, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request map[string]any
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if request["stream"] != true || request["model"] != "fixture" {
					t.Error(request)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(v any) { raw, _ := json.Marshal(v); fmt.Fprintf(w, "data: %s\n\n", raw) }
				switch format {
				case modelapi.Chat:
					send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "hello", "tool_calls": []any{map[string]any{"index": 0, "id": "call1", "function": map[string]any{"name": "read", "arguments": "{\"path\":"}}}}}}})
					send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"arguments": "\"file\"}"}}}}, "finish_reason": "tool_calls"}}, "usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 3}})
					fmt.Fprint(w, "data: [DONE]\n\n")
				case modelapi.Anthropic:
					send(map[string]any{"type": "message_start", "message": map[string]any{"usage": map[string]any{"input_tokens": 12}}})
					send(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
					send(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "hello"}})
					send(map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "tool_use", "id": "call1", "name": "read", "input": map[string]any{}}})
					send(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "input_json_delta", "partial_json": "{\"path\":"}})
					send(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "input_json_delta", "partial_json": "\"file\"}"}})
					send(map[string]any{"type": "content_block_stop", "index": 1})
					send(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use"}, "usage": map[string]any{"output_tokens": 3}})
					send(map[string]any{"type": "message_stop"})
				case modelapi.Responses:
					send(map[string]any{"type": "response.output_text.delta", "delta": "hello"})
					send(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "hello"}}}, map[string]any{"type": "function_call", "call_id": "call1", "name": "read", "arguments": "{\"path\":\"file\"}"}}, "usage": map[string]any{"input_tokens": 12, "output_tokens": 3, "total_tokens": 15}}})
				}
			}))
			defer server.Close()
			client := New(modelapi.Config{BaseURL: server.URL, Model: "fixture", Format: format})
			got := ""
			response, err := client.Stream(context.Background(), contract.Request{System: "fixture", Messages: []contract.Message{{Role: "user", Text: "read"}}, Tools: []contract.Tool{{Name: "read", Schema: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}}}, MaxOutput: 100}, func(s string) error { got += s; return nil })
			if err != nil || got != "hello" || response.Text != "hello" || len(response.Calls) != 1 || string(response.Calls[0].Arguments) != `{"path":"file"}` || response.Usage.Total != 15 {
				t.Fatalf("%+v delta=%q err=%v", response, got, err)
			}
		})
	}
}
func TestUnsetMaxOutputIsOmittedFromProviderRequest(t *testing.T) {
	for _, tc := range []struct{ format, key string }{
		{modelapi.Responses, "max_output_tokens"},
		{modelapi.Chat, "max_tokens"},
	} {
		for _, limit := range []int{0, 100} {
			t.Run(fmt.Sprintf("%s/%d", tc.format, limit), func(t *testing.T) {
				var body map[string]any
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					w.Header().Set("Content-Type", "application/json")
					if tc.format == modelapi.Responses {
						fmt.Fprint(w, `{"status":"completed","output":[]}`)
						return
					}
					fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
				}))
				defer server.Close()
				_, err := New(modelapi.Config{BaseURL: server.URL, Model: "fixture", Format: tc.format}).Stream(context.Background(), contract.Request{Messages: []contract.Message{{Role: "user", Text: "fixture"}}, MaxOutput: limit}, nil)
				if err != nil {
					t.Fatal(err)
				}
				value, present := body[tc.key]
				if limit == 0 && present {
					t.Fatalf("%s must stay unset so the provider decides, got %v", tc.key, value)
				}
				if limit > 0 && (!present || value != float64(limit)) {
					t.Fatalf("%s=%v present=%t, want %d", tc.key, value, present, limit)
				}
			})
		}
	}
}

func TestBrokenStreamIsNotRetried(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
	}))
	defer server.Close()
	p := New(modelapi.Config{BaseURL: server.URL, Model: "fixture", Format: modelapi.Responses})
	_, err := p.Stream(context.Background(), contract.Request{Messages: []contract.Message{{Role: "user", Text: "hello"}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "完整结束") || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestInvalidToolBatchWithValidPrefix(t *testing.T) {
	for _, tc := range []struct{ code, id, args string }{
		{"missing_call_id", "", "{}"},
		{"duplicate_call_id", "private-id", "{}"},
		{"invalid_tool_arguments", "next", `{"private-id":`},
	} {
		t.Run(tc.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","call_id":"private-id","name":"read","arguments":"{}"},{"type":"function_call","call_id":%q,"name":"read","arguments":%q}]}}`+"\n\n", tc.id, tc.args)
			}))
			defer server.Close()
			client := New(modelapi.Config{BaseURL: server.URL, Model: "fixture", Format: modelapi.Responses})
			response, err := client.Stream(context.Background(), contract.Request{Messages: []contract.Message{{Role: "user", Text: "fixture"}}}, nil)
			if !modelapi.IsToolCallError(err) || !strings.Contains(err.Error(), tc.code) || strings.Contains(err.Error(), "private-id") || len(response.Calls) != 0 {
				t.Fatalf("calls=%d err=%v", len(response.Calls), err)
			}
			if tc.code == "invalid_tool_arguments" {
				want := fmt.Sprintf("第 %d 字节处意外结束（EOF）", len(tc.args)+1)
				if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "分片数") || strings.Contains(err.Error(), "结束原因") {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestChatArgumentErrorIncludesOnlyObservedMetadata(t *testing.T) {
	// Include a multibyte field so a character index cannot pass for a byte offset.
	const prefix = `{"测试":"private-value",`
	const invalid = prefix + "}"
	for _, transport := range []string{"sse", "json"} {
		t.Run(transport, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if transport == "json" {
					fmt.Fprintf(w, `{"choices":[{"finish_reason":"private-finish","message":{"tool_calls":[{"id":"first","function":{"name":"read","arguments":"{}"}},{"id":"second","function":{"name":"read","arguments":%q}}]}}]}`, invalid)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				// Interleaved indices: one argument fragment for the valid call, two for the invalid one.
				fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"second","function":{"name":"read","arguments":%q}},{"index":0,"id":"first","function":{"name":"read","arguments":"{}"}}]}}]}`+"\n\n", prefix)
				fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()
			client := New(modelapi.Config{BaseURL: server.URL, Model: "fixture", Format: modelapi.Chat})
			response, err := client.Stream(context.Background(), contract.Request{}, nil)
			if !modelapi.IsToolCallError(err) || len(response.Calls) != 0 {
				t.Fatalf("calls=%d err=%v", len(response.Calls), err)
			}
			message := err.Error()
			wants := []string{"第 2 个工具调用", fmt.Sprintf("（%d 字节）", len(invalid)), fmt.Sprintf("语法错误位于第 %d 字节", len(prefix)+1)}
			if transport == "sse" {
				wants = append(wants, "结束原因 tool_calls", "参数分片数 2")
			} else {
				wants = append(wants, "结束原因 other")
				if strings.Contains(message, "分片数") {
					t.Fatal(message)
				}
			}
			for _, want := range wants {
				if !strings.Contains(message, want) {
					t.Fatalf("missing %q: %s", want, message)
				}
			}
			if strings.Contains(message, "private") || strings.Contains(message, "测试") {
				t.Fatalf("upstream content leaked in diagnostic: %s", message)
			}
		})
	}
}

func TestProviderOpaqueReasoningSurvivesClientRestart(t *testing.T) {
	for _, format := range []string{modelapi.Anthropic, modelapi.Responses} {
		t.Run(format, func(t *testing.T) {
			n := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n++
				var input map[string]any
				json.NewDecoder(r.Body).Decode(&input)
				w.Header().Set("Content-Type", "application/json")
				if n == 2 {
					raw, _ := json.Marshal(input)
					if format == modelapi.Anthropic && !strings.Contains(string(raw), "fixture-signature") {
						t.Error("signature lost across resume")
					}
					if format == modelapi.Responses && !strings.Contains(string(raw), "fixture-encrypted") {
						t.Error("reasoning item lost across resume")
					}
				}
				if format == modelapi.Anthropic {
					if n == 1 {
						json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "thinking", "thinking": "", "signature": "fixture-signature"}, map[string]any{"type": "tool_use", "id": "call1", "name": "read", "input": map[string]any{}}}, "stop_reason": "tool_use"})
					} else {
						json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": "done"}}, "stop_reason": "end_turn"})
					}
				} else {
					output := []any{map[string]any{"type": "reasoning", "id": "rs1", "summary": []any{map[string]any{"type": "summary_text", "text": "private-fixture"}}, "encrypted_content": "fixture-encrypted"}, map[string]any{"type": "function_call", "call_id": "call1", "name": "read", "arguments": "{}"}}
					if n == 2 {
						output = []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}}
					}
					json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": output})
				}
			}))
			defer server.Close()
			config := modelapi.Config{BaseURL: server.URL, Model: "fixture", Format: format}
			req := contract.Request{Messages: []contract.Message{{Role: "user", Text: "read"}}, Tools: []contract.Tool{{Name: "read", Schema: map[string]any{"type": "object", "properties": map[string]any{}}}}, MaxOutput: 100}
			first, err := New(config).Stream(context.Background(), req, nil)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := json.Marshal(first)
			if err != nil || strings.Contains(string(stored), "private-fixture") {
				t.Fatalf("reasoning summary escaped the adapter: %v", err)
			}
			req.Messages = append(req.Messages, contract.Message{Role: "assistant", Calls: first.Calls, Native: first.Native}, contract.Message{Role: "tool", CallID: "call1", Text: "fixture"})
			second, err := New(config).Stream(context.Background(), req, nil)
			if err != nil || second.Text != "done" {
				t.Fatal(second, err)
			}
		})
	}
}

func TestProviderDiscardsChatReasoning(t *testing.T) {
	for _, transport := range []string{"json", "sse"} {
		t.Run(transport, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var body json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil || strings.Contains(string(body), "reasoning_content") {
					t.Error("legacy reasoning must not be replayed")
				}
				const usage = `"usage":{"completion_tokens":8192,"completion_tokens_details":{"reasoning_tokens":6483}}`
				if transport == "sse" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"private-fixture\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}],%s}\n\ndata: [DONE]\n\n", usage)
					return
				}
				fmt.Fprint(w, `{"choices":[{"finish_reason":"length","message":{"content":"partial","reasoning_content":"private-fixture"}}],`+usage+`}`)
			}))
			defer server.Close()
			var visible strings.Builder
			request := contract.Request{Messages: []contract.Message{{Role: "assistant", Reasoning: "legacy-fixture", Calls: []contract.Call{{ID: "fixture", Name: "read", Arguments: json.RawMessage(`{}`)}}}}, MaxOutput: 8192}
			response, err := New(modelapi.Config{BaseURL: server.URL, Model: "fixture", Format: modelapi.Chat}).Stream(context.Background(), request, func(text string) error {
				visible.WriteString(text)
				return nil
			})
			if err != nil || response.Reasoning != "" || len(response.Native) != 0 || response.Text != "partial" || visible.String() != "partial" || !response.Incomplete || response.Usage.Reasoning != 6483 {
				t.Fatalf("unexpected response, visible output or usage: %+v, %q, %v", response, visible.String(), err)
			}
		})
	}
}

func TestProviderRejectsReadableAnthropicThinkingForToolContinuation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, `{"content":[{"type":"thinking","thinking":"private-fixture","signature":"fixture-signature"},{"type":"tool_use","id":"fixture","name":"read","input":{}}],"stop_reason":"tool_use"}`)
	}))
	defer server.Close()
	response, err := New(modelapi.Config{BaseURL: server.URL, Model: "fixture", Format: modelapi.Anthropic}).Stream(context.Background(), contract.Request{MaxOutput: 100}, nil)
	if err == nil || !strings.Contains(err.Error(), "隐私策略") || len(response.Calls) != 0 || len(response.Native) != 0 {
		t.Fatalf("expected incompatible tool continuation to stop: %+v, %v", response, err)
	}
}
