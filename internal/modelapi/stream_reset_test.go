package modelapi

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func resetConnection(w http.ResponseWriter) {
	if hijacker, ok := w.(http.Hijacker); ok {
		if conn, _, err := hijacker.Hijack(); err == nil {
			if tcp, ok := conn.(*net.TCPConn); ok {
				tcp.SetLinger(0)
			}
			conn.Close()
		}
	}
}

func TestTransportResetBeforeOutputIsRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			// Flush headers first so the reset lands while reading the stream,
			// matching the mid-stream connection resets seen in production.
			w.Header().Set("Content-Type", "text/event-stream")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			resetConnection(w)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2,\"total_tokens\":7}}}\n\n")
	}))
	defer server.Close()
	client := New(Config{BaseURL: server.URL, Model: "fixture", Format: Responses})
	result, err := client.Stream(context.Background(), map[string]any{"input": []any{map[string]any{"role": "user", "content": "hi"}}}, nil)
	if err != nil || Text(result) != "ok" || calls.Load() != 2 {
		t.Fatalf("text=%q attempts=%d err=%v", Text(result), calls.Load(), err)
	}
}

func TestTransportFailureAtRequestPhaseIsRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			resetConnection(w)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2,\"total_tokens\":7}}}\n\n")
	}))
	defer server.Close()
	client := New(Config{BaseURL: server.URL, Model: "fixture", Format: Responses})
	result, err := client.Stream(context.Background(), map[string]any{"input": []any{map[string]any{"role": "user", "content": "hi"}}}, nil)
	if err != nil || Text(result) != "ok" || calls.Load() != 2 {
		t.Fatalf("text=%q attempts=%d err=%v", Text(result), calls.Load(), err)
	}
}

func TestTransportResetAfterPartialOutputIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"par\"}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		resetConnection(w)
	}))
	defer server.Close()
	client := New(Config{BaseURL: server.URL, Model: "fixture", Format: Responses})
	_, err := client.Stream(context.Background(), map[string]any{"input": []any{map[string]any{"role": "user", "content": "hi"}}}, nil)
	if err == nil || calls.Load() != 1 {
		t.Fatalf("partial output must not be retried: attempts=%d err=%v", calls.Load(), err)
	}
}
