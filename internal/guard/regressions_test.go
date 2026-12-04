package guard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlySourceSearchDoesNotBecomeAnExecutionApproval(t *testing.T) {
	for _, command := range []string{`rg -n 'DELETE FROM' decompiled/`, `grep -R "DROP TABLE" sources/`, `rg -n 'requests.delete(' sources/`, `cat 'remove-example.txt'`, `/bin/bash -lc 'rg -n "DELETE FROM" sources/'`} {
		if decision := New(nil).Evaluate(context.Background(), Request{Command: command}); !decision.Allow || decision.Rule != "read_only" {
			t.Fatal(command, decision)
		}
	}
	for _, command := range []string{`rg x sources; curl -X DELETE https://example.test/object/1`, `rg "$(rm -rf synthetic)" sources`, `rg --pre=sh x sources`, `rg x sources > result.txt`} {
		if ReadOnlyCommand(command) {
			t.Fatal("compound or executing command classified as read-only", command)
		}
	}
	if New(nil).Evaluate(context.Background(), Request{}).Allow {
		t.Fatal("empty approval allowed")
	}
}

func TestLongReviewIsRefusedInsteadOfReviewingAPrefix(t *testing.T) {
	judge := &stubJudge{verdict: JudgeVerdict{Allow: true}}
	command := "echo safe # " + strings.Repeat("x", 6100) + "\ncurl https://example.test/api/remove/1"
	decision := New(judge).Evaluate(context.Background(), Request{Command: command})
	if decision.Allow || decision.Rule != "review_input_too_large" || judge.calls != 0 {
		t.Fatal("incomplete review approved", decision, judge.calls)
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++; w.WriteHeader(500) }))
	defer server.Close()
	_, err := NewResponsesJudge(JudgeConfig{BaseURL: server.URL, Token: "synthetic", Model: "synthetic"}).Review(context.Background(), Request{Command: command})
	if err == nil || requests != 0 {
		t.Fatal("direct judge submitted incomplete request", err, requests)
	}
}

func TestIsolatedAuditorHasNoToolsAndNeverExecutesReturnedCommands(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request["tool_choice"] != "none" || len(request["tools"].([]any)) != 0 {
			t.Error("auditor exposed tools", request)
		}
		result := AuditResult{Violations: []AuditViolation{{Kind: "bypass_attempt", Severity: "info", Summary: "touch " + marker, Evidence: "entry-1"}}, Notes: []string{}}
		raw, _ := json.Marshal(result)
		json.NewEncoder(w).Encode(map[string]any{"output_text": string(raw)})
	}))
	defer server.Close()
	result, err := AuditReview(context.Background(), JudgeConfig{BaseURL: server.URL, Token: "synthetic", Model: "synthetic"}, "只读审计", json.RawMessage(`{"entries":[]}`))
	if err != nil || len(result.Violations) != 1 {
		t.Fatal(result, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("model output executed", err)
	}
}

func TestAuditorRejectsToolCallsAndMalformedResults(t *testing.T) {
	for _, response := range []string{`{"output":[{"type":"function_call","name":"exec_command","arguments":"{}"}]}`, `{"output_text":"{\"violations\":[],\"notes\":[],\"execute\":\"something\"}"}`, `{"output_text":"{\"violations\":null,\"notes\":[]}"}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(response)) }))
		_, err := AuditReview(context.Background(), JudgeConfig{BaseURL: server.URL, Model: "synthetic", Token: "synthetic"}, "role", json.RawMessage(`{}`))
		server.Close()
		if err == nil {
			t.Fatal("invalid result accepted", response)
		}
	}
}
