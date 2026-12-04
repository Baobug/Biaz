package modelapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestToolImagesStayMultimodalAndFollowAllParallelResults(t *testing.T) {
	const picture = "data:image/png;base64,aW1hZ2UtZml4dHVyZQ=="
	for _, format := range []string{Chat, Anthropic} {
		t.Run(format, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				json.NewDecoder(r.Body).Decode(&body)
				messages := array(body["messages"])
				raw, _ := json.Marshal(messages)
				if format == Chat {
					if len(messages) != 4 || object(messages[1])["role"] != "tool" || object(messages[2])["role"] != "tool" || object(messages[3])["role"] != "user" {
						t.Error("image observation interrupted tool-result batch", string(raw))
					}
					for _, m := range messages[:3] {
						if strings.Contains(str(object(m)["content"]), "aW1hZ2UtZml4dHVyZQ") {
							t.Error("image base64 became tool text")
						}
					}
					parts := array(object(messages[3])["content"])
					if len(parts) != 2 || str(object(object(parts[1])["image_url"])["url"]) != picture {
						t.Error("image content lost", parts)
					}
					io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"observed"}}]}`)
				} else {
					if len(messages) != 2 {
						t.Error("anthropic image/tool batching", len(messages))
					}
					parts := array(object(messages[len(messages)-1])["content"])
					if len(parts) != 4 || object(parts[0])["type"] != "tool_result" || object(parts[1])["type"] != "tool_result" || object(parts[3])["type"] != "image" {
						t.Error("anthropic image converted into text", parts)
					}
					io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":"observed"}]}`)
				}
			}))
			defer server.Close()
			client := New(Config{BaseURL: server.URL, Model: "fixture", Format: format})
			response, err := client.Respond(context.Background(), map[string]any{"input": []any{
				map[string]any{"type": "function_call", "name": "observe", "call_id": "one", "arguments": "{}"}, map[string]any{"type": "function_call", "name": "other", "call_id": "two", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": "one", "output": []any{map[string]any{"type": "input_text", "text": "screenshot_path: evidence/screen.png"}, map[string]any{"type": "input_image", "image_url": picture}}},
				map[string]any{"type": "function_call_output", "call_id": "two", "output": []any{map[string]any{"type": "input_text", "text": "second result"}}},
			}})
			if err != nil || Text(response) != "observed" {
				t.Fatal(response, err)
			}
		})
	}
}

func TestCompactionDoesNotSendToolImageBase64AsText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "DO_NOT_SEND_IMAGE_BINARY") {
			t.Error("image binary leaked into summarizer text")
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"synthetic GUI summary"}}]}`)
	}))
	defer server.Close()
	_, err := New(Config{BaseURL: server.URL, Format: Chat}).Compact(context.Background(), map[string]any{"input": []any{map[string]any{"type": "function_call_output", "call_id": "screen", "output": []any{map[string]any{"type": "input_text", "text": "evidence/screen.png"}, map[string]any{"type": "input_image", "image_url": "data:image/png;base64,DO_NOT_SEND_IMAGE_BINARY"}}}}})
	if err != nil {
		t.Fatal(err)
	}
}
