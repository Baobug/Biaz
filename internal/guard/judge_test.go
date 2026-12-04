package guard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResponsesJudgeReview(t *testing.T) {
	var path, auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		auth = r.Header.Get("Authorization")
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body["model"] != "test-model" {
			t.Errorf("model = %v", body["model"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output_text":"{\"allow\":false,\"category\":\"delete_endpoint\",\"reason\":\"批量删除接口\"}"}`))
	}))
	defer server.Close()

	judge := NewResponsesJudge(JudgeConfig{BaseURL: server.URL + "/", Model: "test-model", Token: "secret", Client: server.Client()})
	verdict, err := judge.Review(context.Background(), Request{Command: "curl https://api.example.test/api/delete/1", Module: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	if verdict.Allow || verdict.Category != "delete_endpoint" || verdict.Reason != "批量删除接口" {
		t.Fatalf("unexpected verdict: %+v", verdict)
	}
	if path != "/responses" || auth != "Bearer secret" {
		t.Fatalf("path=%q auth=%q", path, auth)
	}
}

func TestResponsesJudgeHonorsConfiguredHeaderAndReceivesPolicy(t *testing.T) {
	policy := DefaultPolicy("task", "system_default")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "fixture-key" || r.Header.Get("Authorization") != "" {
			t.Error("review used different auth from configured provider")
		}
		var request struct {
			Input string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		var input struct {
			Policy PolicySnapshot `json:"policy"`
		}
		if json.Unmarshal([]byte(request.Input), &input) != nil || input.Policy.Digest != policy.Digest {
			t.Error("actual review policy lost")
		}
		_, _ = w.Write([]byte(`{"output_text":"{\"allow\":true,\"category\":\"safe\",\"reason\":\"fixture\"}"}`))
	}))
	defer server.Close()
	judge := NewResponsesJudge(JudgeConfig{BaseURL: server.URL, Model: "fixture", Token: "fixture-key", AuthMode: "x-api-key", Client: server.Client()})
	if result, err := judge.Review(context.Background(), Request{Command: "curl https://api.example.test/profile", Policy: &policy}); err != nil || !result.Allow {
		t.Fatal(result, err)
	}
}

func TestResponsesJudgeErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied", http.StatusUnauthorized)
	}))
	defer server.Close()
	judge := NewResponsesJudge(JudgeConfig{BaseURL: server.URL, Model: "test-model", Token: "secret", Client: server.Client()})
	if _, err := judge.Review(context.Background(), Request{Command: "curl -I https://x"}); err == nil {
		t.Fatal("expected error for non-2xx response")
	}
	if _, err := NewResponsesJudge(JudgeConfig{}).Review(context.Background(), Request{}); err == nil {
		t.Fatal("expected error for missing configuration")
	}
}
