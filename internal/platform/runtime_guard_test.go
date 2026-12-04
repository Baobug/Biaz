package platform

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
	"baiz/internal/guard"
)

type platformStubJudge struct {
	verdict guard.JudgeVerdict
	err     error
	seen    []string
}

func (s *platformStubJudge) Review(_ context.Context, req guard.Request) (guard.JudgeVerdict, error) {
	s.seen = append(s.seen, req.Command)
	return s.verdict, s.err
}

func guardFixture(t *testing.T, judge guard.Judge) (*taskGuard, *Store, Task, string) {
	t.Helper()
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	saveProvider(t, s)
	task, e := s.CreateTaskWithOptions(p.ID, "guard", "backend", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test", TimeoutSeconds: 30}})
	if e != nil {
		t.Fatal(e)
	}
	q := QueueEntry{ID: "queue-guard", ProjectID: p.ID, TaskID: task.ID, Module: "backend", Status: "running"}
	if e := s.transaction(func(tx *sql.Tx) error { return save(tx, moduleQueueKind, q.ID, q) }); e != nil {
		t.Fatal(e)
	}
	rt := NewRuntimeIntegration(s, "fake")
	t.Cleanup(rt.Close)
	workspace := t.TempDir()
	return newTaskGuard(context.Background(), rt, task, q, "run-guard", workspace, newSecretSet(), judge), s, task, workspace
}

func readGuardLog(t *testing.T, path string) []guardAuditEntry {
	t.Helper()
	file, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer file.Close()
	entries := []guardAuditEntry{}
	scan := bufio.NewScanner(file)
	for scan.Scan() {
		var entry guardAuditEntry
		if e := json.Unmarshal(scan.Bytes(), &entry); e != nil {
			t.Fatal(e)
		}
		entries = append(entries, entry)
	}
	if e := scan.Err(); e != nil {
		t.Fatal(e)
	}
	return entries
}

func guardEvents(t *testing.T, s *Store, taskID string) []Event {
	t.Helper()
	task, e := s.Task(taskID)
	if e != nil {
		t.Fatal(e)
	}
	events := []Event{}
	for _, event := range task.Events {
		if event.Kind == "guard" {
			events = append(events, event)
		}
	}
	return events
}

func TestTaskGuardBlocksDeleteMethodAndWritesAudit(t *testing.T) {
	g, s, task, workspace := guardFixture(t, nil)
	decision, e := g.approve(agent.ApprovalRequest{Kind: "command", Command: "curl -X DELETE https://api.baiz.test/users/1", CWD: workspace, ThreadID: "thread-1", ItemID: "item-1"})
	if e != nil || decision.Allow {
		t.Fatalf("delete method was not blocked: %+v %v", decision, e)
	}
	if !strings.Contains(decision.Reason, "DELETE") {
		t.Fatalf("unexpected reason: %s", decision.Reason)
	}
	entries := readGuardLog(t, filepath.Join(workspace, ".guard", "audit.jsonl"))
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d", len(entries))
	}
	entry := entries[0]
	if entry.Allowed || entry.Category != "delete_method" || entry.RunID != "run-guard" || entry.Module != "backend" || entry.ThreadID != "thread-1" || entry.ItemID != "item-1" {
		t.Fatalf("unexpected audit entry: %+v", entry)
	}
	host := filepath.Join(s.Root, "guard", task.ProjectID, task.ID, "queue-guard.jsonl")
	if hostEntries := readGuardLog(t, host); len(hostEntries) != 1 || hostEntries[0].Category != "delete_method" {
		t.Fatalf("host audit log missing: %+v", hostEntries)
	}
	events := guardEvents(t, s, task.ID)
	if len(events) != 1 || !strings.Contains(events[0].Message, "拦截") || !strings.Contains(events[0].Message, "delete_method") {
		t.Fatalf("guard event missing: %+v", events)
	}
	totals, text := taskGuardSummary(g.rt, task.ProjectID, task.ID)
	if totals.Total != 1 || totals.Blocked != 1 || !strings.Contains(text, "拦截 1 次") {
		t.Fatalf("unexpected totals: %+v %s", totals, text)
	}
}

func TestTaskGuardDeniesWhenHostAuditCannotBeWritten(t *testing.T) {
	g, s, task, workspace := guardFixture(t, nil)
	if err := os.WriteFile(filepath.Join(s.Root, "guard"), []byte("synthetic obstruction"), 0600); err != nil {
		t.Fatal(err)
	}
	decision, err := g.approve(agent.ApprovalRequest{Kind: "command", Command: "echo harmless", CWD: workspace})
	if err != nil || decision.Allow || !strings.Contains(decision.Reason, "审计写入失败") {
		t.Fatal("must not allow an unaudited command", decision, err)
	}
	if events := guardEvents(t, s, task.ID); len(events) != 1 || !strings.Contains(events[0].Message, "审计写入失败") {
		t.Fatal("audit failure was silently ignored", events)
	}
}

func TestTaskGuardWarnsWhenWorkspaceAuditCopyCannotBeWritten(t *testing.T) {
	g, s, task, workspace := guardFixture(t, nil)
	if err := os.WriteFile(filepath.Join(workspace, ".guard"), []byte("synthetic obstruction"), 0600); err != nil {
		t.Fatal(err)
	}
	decision, err := g.approve(agent.ApprovalRequest{Kind: "command", Command: "echo harmless", CWD: workspace})
	if err != nil || !decision.Allow {
		t.Fatal("workspace copy must not override the authoritative decision", decision, err)
	}
	entries := readGuardLog(t, filepath.Join(s.Root, "guard", task.ProjectID, task.ID, "queue-guard.jsonl"))
	if len(entries) != 1 || !entries[0].Allowed {
		t.Fatal("host audit missing", entries)
	}
	if events := guardEvents(t, s, task.ID); len(events) != 1 || !strings.Contains(events[0].Message, "副本写入失败") {
		t.Fatal("workspace audit failure was silently ignored", events)
	}
}

func TestTaskGuardAIReviewOutcomes(t *testing.T) {
	command := "curl https://api.baiz.test/api/users/1/remove"
	allowJudge := &platformStubJudge{verdict: guard.JudgeVerdict{Allow: true, Category: "delete_endpoint", Reason: "单个自有账号资源"}}
	g, s, task, workspace := guardFixture(t, allowJudge)
	decision, e := g.approve(agent.ApprovalRequest{Kind: "command", Command: command, CWD: workspace})
	if e != nil || !decision.Allow || len(allowJudge.seen) != 1 {
		t.Fatalf("reviewed request was not allowed: %+v %v", decision, e)
	}
	entries := readGuardLog(t, filepath.Join(workspace, ".guard", "audit.jsonl"))
	if len(entries) != 1 || !entries[0].Allowed || !entries[0].Reviewed || entries[0].Category != "delete_endpoint" || entries[0].JudgeReason != "单个自有账号资源" {
		t.Fatalf("review decision not audited: %+v", entries)
	}
	events := guardEvents(t, s, task.ID)
	if len(events) != 1 || !strings.Contains(events[0].Message, "放行") {
		t.Fatalf("reviewed allow not reported: %+v", events)
	}
	totals, _ := taskGuardSummary(g.rt, task.ProjectID, task.ID)
	if totals.Reviewed != 1 || totals.Blocked != 0 {
		t.Fatalf("unexpected review totals: %+v", totals)
	}

	blockJudge := &platformStubJudge{verdict: guard.JudgeVerdict{Allow: false, Category: "delete_endpoint", Reason: "疑似批量删除"}}
	g, s, task, workspace = guardFixture(t, blockJudge)
	decision, e = g.approve(agent.ApprovalRequest{Kind: "command", Command: command, CWD: workspace})
	if e != nil || decision.Allow {
		t.Fatalf("reviewed request was not blocked: %+v %v", decision, e)
	}
	entries = readGuardLog(t, filepath.Join(workspace, ".guard", "audit.jsonl"))
	if len(entries) != 1 || entries[0].Allowed || !entries[0].Reviewed || !strings.Contains(entries[0].Reason, "疑似批量删除") {
		t.Fatalf("reviewed block not audited: %+v", entries)
	}
	events = guardEvents(t, s, task.ID)
	if len(events) != 1 || !strings.Contains(events[0].Message, "复核后拦截") {
		t.Fatalf("reviewed block not reported: %+v", events)
	}
}

func TestTaskGuardDeniesEscalationsAndUnknownApprovals(t *testing.T) {
	g, s, task, workspace := guardFixture(t, nil)
	for _, req := range []agent.ApprovalRequest{
		{Kind: "file_change", Command: "patch"},
		{Kind: "legacy_patch", Command: "patch"},
		{Kind: "permissions", CWD: workspace},
		{Kind: "network_access"},
	} {
		decision, e := g.approve(req)
		if e != nil || decision.Allow {
			t.Fatalf("%s was not denied: %+v %v", req.Kind, decision, e)
		}
	}
	entries := readGuardLog(t, filepath.Join(workspace, ".guard", "audit.jsonl"))
	if len(entries) != 4 {
		t.Fatalf("audit entries = %d", len(entries))
	}
	for _, entry := range entries {
		if entry.Allowed {
			t.Fatalf("escalation audited as allowed: %+v", entry)
		}
	}
	if events := guardEvents(t, s, task.ID); len(events) != 3 {
		t.Fatalf("escalation events = %d", len(events))
	}
	if totals, _ := taskGuardSummary(g.rt, task.ProjectID, task.ID); totals.Blocked != 4 {
		t.Fatalf("unexpected totals: %+v", totals)
	}
}

func TestTaskGuardInspectsScripts(t *testing.T) {
	g, s, task, workspace := guardFixture(t, nil)
	writeScript := func(name, body string) string {
		path := filepath.Join(workspace, name)
		if e := os.WriteFile(path, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		return path
	}
	writeScript("safe.sh", "echo hello\n")
	writeScript("destroy.sh", "rm -rf build\n")
	writeScript("outer.sh", "bash inner.sh\n")
	writeScript("inner.sh", "find . -delete\n")
	writeScript("safe.sql", "SELECT 1;\n")
	writeScript("destroy.sql", "DELETE FROM users;\n")
	outside := filepath.Join(t.TempDir(), "outside.sh")
	if e := os.WriteFile(outside, []byte("echo hello\n"), 0600); e != nil {
		t.Fatal(e)
	}

	for _, tc := range []struct {
		name, command, rule string
		allow               bool
	}{
		{"safe", "bash safe.sh", "", true},
		{"direct", "bash destroy.sh", "destructive_file", false},
		{"nested", "bash outer.sh", "destructive_file", false},
		{"outside", "bash " + outside, "script_outside_workspace", false},
		{"missing", "bash missing.sh", "script_unreadable", false},
		{"sql_safe", "mysql < safe.sql", "", true},
		{"sql_destructive", "mysql < destroy.sql", "destructive_sql", false},
	} {
		decision, e := g.approve(agent.ApprovalRequest{Kind: "command", Command: tc.command, CWD: workspace})
		if e != nil || decision.Allow != tc.allow {
			t.Fatalf("%s: unexpected decision %+v %v", tc.name, decision, e)
		}
		if !tc.allow && !strings.Contains(decision.Reason, "脚本") {
			t.Fatalf("%s: script context missing from reason: %s", tc.name, decision.Reason)
		}
	}
	entries := readGuardLog(t, filepath.Join(workspace, ".guard", "audit.jsonl"))
	if len(entries) != 7 || !entries[0].Allowed || entries[1].Allowed || !entries[5].Allowed || entries[6].Allowed {
		t.Fatalf("unexpected audit entries: %+v", entries)
	}
	for _, entry := range entries[1:5] {
		if entry.Allowed {
			t.Fatalf("unsafe script allowed: %+v", entry)
		}
	}
	_ = s
	_ = task
}

func TestTaskGuardPreservesOriginalCredentialsInAuditAndEvents(t *testing.T) {
	g, s, task, workspace := guardFixture(t, nil)
	secrets := newSecretSet()
	secrets.add("super-secret-token")
	g.secrets = secrets
	command := "curl -X DELETE 'https://api.baiz.test/users/1?token=super-secret-token'"
	decision, e := g.approve(agent.ApprovalRequest{Kind: "command", Command: command, CWD: workspace})
	if e != nil || decision.Allow {
		t.Fatalf("delete method was not blocked: %+v %v", decision, e)
	}
	raw, e := os.ReadFile(filepath.Join(workspace, ".guard", "audit.jsonl"))
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(raw), "super-secret-token") || strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("credential changed in audit log: %s", raw)
	}
	events := guardEvents(t, s, task.ID)
	if len(events) != 1 || !strings.Contains(events[0].Message, "super-secret-token") || strings.Contains(events[0].Message, "[REDACTED]") {
		t.Fatalf("credential changed in task event: %+v", events)
	}
}
