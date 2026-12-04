package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
	"baiz/internal/traffic"
)

func TestEmptyCandidatesGetOneFollowupOnOriginalThread(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	calls := 0
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		if err := cb.Thread("original-root"); err != nil {
			return "", err
		}
		if calls == 1 {
			return `{"summary":"发现弱信号","steps":[],"dynamic_validation":{"status":"blocked","detail":"待补投递入口"},"findings":[],"weak_signals":[{"name":"route-lead","type":"note","value":"unproven source to sink","source":"synthetic.java:1","research":{"kind":"weak_signal","truth":"unknown"}}]}`, nil
		}
		if calls != 2 || spec.ThreadID != "original-root" || !strings.Contains(spec.Prompt, "定向补证") || !strings.Contains(spec.Prompt, "intel_") {
			t.Fatal("followup did not reuse bound root", calls, spec.ThreadID, spec.Prompt)
		}
		return `{"summary":"已定向核实，缺自有账号，保留 unknown","steps":[],"dynamic_validation":{"status":"blocked","detail":"具体条件缺失，未认定漏洞"},"findings":[]}`, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, _ := s.Task(task.ID)
	if calls != 2 || after.Status != "completed" || len(after.Findings) != 0 {
		t.Fatal(calls, after.Status)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		q, e := get[QueueEntry](tx, moduleQueueKind, task.ID+"_backend")
		if e != nil {
			return e
		}
		if q.ResearchFollowups != 1 {
			t.Fatal(q)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	root, _ := s.taskDirectory(task)
	files, _ := filepath.Glob(filepath.Join(root, "artifacts", "runs", "*-before-followup.txt"))
	if len(files) != 1 {
		t.Fatal("initial output lost", files)
	}
}

func TestConversationDeltasSurviveDisconnectAndPreserveSplitCredentials(t *testing.T) {
	root := t.TempDir()
	secrets := newSecretSet()
	secrets.add("synthetic-platform-credential")
	c, err := newRuntimeConversation(root, "run", secrets)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"已有分析\nsynthetic-platform-", "credential\n证据位置 test.java:1"} {
		if err = c.record(agent.MessageObservation{ThreadID: "root", TurnID: "turn", ItemID: "root-message", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if err = c.record(agent.MessageObservation{ThreadID: "child", TurnID: "turn-child", ItemID: "child-message", Text: "子线程真实增量"}); err != nil {
		t.Fatal(err)
	}
	if err = c.close(); err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(root, "artifacts/conversations/run/index.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), "child") {
		t.Fatal("child missing", string(index))
	}
	var entry map[string]string
	if err = json.Unmarshal([]byte(strings.Split(strings.TrimSpace(string(index)), "\n")[0]), &entry); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, entry["path"]))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "synthetic-platform-credential") || strings.Contains(string(raw), "[REDACTED]") || !strings.Contains(string(raw), "test.java:1") {
		t.Fatal("original stream data changed", string(raw))
	}
}

func TestRuntimeCheckpointUsesReferencesWithinTwelveKiB(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	spec, _, err := rt.prepare(task, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = workspaceWrite(spec.Workspace, "handoff/backend/checkpoint.md", []byte("只继续入口断点")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateIntel(task.ProjectID, task.ID, "token", "synthetic-secret-never-inline", "synthetic"); err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{512, 4096, 12 << 10} {
		text, err := s.runtimeCheckpoint(task.ProjectID, task.ID, "backend", budget, true)
		if err != nil || len(text) > min(budget, (12<<10)-512) || strings.Contains(text, "synthetic-secret-never-inline") || !strings.Contains(text, "handoff/backend") {
			t.Fatal(len(text), err, text)
		}
	}
}

func TestLoginRequiredBeforeQueueAndObservedSessionsEncrypted(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	mutateTask(t, s, task.ID, func(t *Task) {
		t.Login = &TaskLoginPreparation{Mode: "install", Status: "awaiting_login", SessionState: "not_provided", RunID: "login-test", CredentialIDs: []string{}}
	})
	if _, err := s.Action(task.ID, "start"); err == nil {
		t.Fatal("task started before human confirmed login")
	}
	task, _ = s.Task(task.ID)
	c := &loginCredentialCollector{}
	x := traffic.Exchange{ID: "own-flow", Source: "device", State: "completed", Method: "GET", Scheme: "https", URL: "https://api.baiz.test/me", Request: traffic.Message{Protocol: "HTTP/1.1", Headers: http.Header{"Cookie": []string{"own_session=synthetic-session-secret"}}}, Response: traffic.Message{Protocol: "HTTP/1.1", Headers: http.Header{}, Body: []byte(`{"access_token":"synthetic-token-secret"}`)}}
	if err := c.save(s, task, "login-test", x); err != nil {
		t.Fatal(err)
	}
	if err := c.save(s, task, "login-test", x); err != nil {
		t.Fatal(err)
	}
	loaded, _ := s.Task(task.ID)
	if len(loaded.Login.CredentialIDs) != 2 || loaded.Login.SessionState != "not_provided" {
		t.Fatal("credentials implied login or duplicate", loaded.Login)
	}
	var bodies string
	s.db.QueryRow("SELECT group_concat(body) FROM intelligence").Scan(&bodies)
	if strings.Contains(bodies, "synthetic-session-secret") || strings.Contains(bodies, "synthetic-token-secret") {
		t.Fatal("credentials stored unencrypted")
	}
	items, err := s.TaskIntelligence(task.ProjectID, task.ID)
	if err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	encoded, _ := json.Marshal(loaded.Login)
	if strings.Contains(string(encoded), "synthetic-") {
		t.Fatal("credential leaked into task context")
	}
}

func TestDisconnectedProtocolKeepsRootAndChildDeltaFiles(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "")
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		for _, id := range []string{"root", "child"} {
			if err := cb.Message(agent.MessageObservation{ThreadID: id, TurnID: id + "-turn", ItemID: id + "-message", Text: id + " partial evidence"}); err != nil {
				return "", err
			}
		}
		return "", fmt.Errorf("synthetic stream disconnect")
	}
	defer rt.Close()
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, _ := s.Task(task.ID)
	if after.Status != "failed" {
		t.Fatal("disconnect reported completion", after.Status)
	}
	root, _ := s.taskDirectory(task)
	paths, _ := filepath.Glob(filepath.Join(root, "artifacts/conversations/*/*.md"))
	all := ""
	for _, path := range paths {
		raw, _ := os.ReadFile(path)
		all += string(raw)
	}
	if !strings.Contains(all, "root partial evidence") || !strings.Contains(all, "child partial evidence") {
		t.Fatal("protocol deltas lost after disconnect", all, paths)
	}
}
