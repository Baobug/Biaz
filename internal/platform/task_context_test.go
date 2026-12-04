package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func contextFixture(t *testing.T) (*RuntimeIntegration, Task, QueueEntry, *intelSession) {
	t.Helper()
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	t.Cleanup(rt.Close)
	rt.RegisterIntelRoutes(http.NewServeMux(), "127.0.0.1:39190")
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	var q QueueEntry
	if err := s.transaction(func(tx *sql.Tx) error {
		var e error
		q, e = get[QueueEntry](tx, moduleQueueKind, task.ID+"_backend")
		if e != nil {
			return e
		}
		q.Status = "running"
		return save(tx, moduleQueueKind, q.ID, q)
	}); err != nil {
		t.Fatal(err)
	}
	_, session := rt.issueIntelSession(task.ProjectID, task.ID, q.ID, "current_run", newSecretSet())
	return rt, task, q, session
}

func TestAgentAssignmentSurvivesRoleUpdatesAndFeedsScopedContext(t *testing.T) {
	rt, task, q, session := contextFixture(t)
	workspace, _ := rt.store.taskDirectory(task)
	run := RuntimeRun{ID: "current_run", ProjectID: task.ProjectID, TaskID: task.ID, Module: q.Module}
	secrets := session.secrets
	secrets.add("synthetic-platform-secret")
	mutateTask(t, rt.store, task.ID, func(task *Task) {
		task.CapabilityUses = []CapabilityUse{{ID: "child_current_run_child", Kind: "agent", Source: "native_agent", RunID: run.ID, ThreadID: "child", Status: "running", Name: "expert", CapabilityID: "expert"}}
	})
	ev := agent.SubagentEvent{Kind: "assignment", AssignmentID: "spawn-call", ThreadID: "child", ParentThreadID: "root", Role: "expert", Tool: "spawnAgent", Prompt: "只补齐 route-marker 深链到容器这一段，复用 evidence/existing；synthetic-platform-secret"}
	if err := rt.recordAgentAssignment(task, q, run, ev, workspace, secrets); err != nil {
		t.Fatal(err)
	}
	if err := rt.recordAgentAssignment(task, q, run, ev, workspace, secrets); err != nil {
		t.Fatal(err)
	}
	var items []agentAssignment
	if err := rt.store.transaction(func(tx *sql.Tx) error { var e error; items, e = taskAssignmentsTx(tx, task.ID); return e }); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !strings.Contains(items[0].Preview, "synthetic-platform-secret") {
		t.Fatal(items)
	}
	mutateTask(t, rt.store, task.ID, func(t *Task) {
		recordSubagentRole(t, run, agent.SubagentEvent{Kind: "turn", ThreadID: "child", Status: "failed"}, runtimeForModule(task, q.Module))
	})
	after, _ := rt.store.Task(task.ID)
	if after.CapabilityUses[0].AssignmentID != items[0].ID || after.CapabilityUses[0].Status != "failed" {
		t.Fatal(after.CapabilityUses)
	}
	raw, err := rt.readTaskContext(session, taskContextRequest{Query: "route-marker", Strategy: "handoff", MaxBytes: 2048, Limit: 12})
	if err != nil || len(raw) > 2048 || !strings.Contains(string(raw), items[0].ID) || !strings.Contains(string(raw), "synthetic-platform-secret") {
		t.Fatal(string(raw), err)
	}
	ev.Prompt = "changed prompt"
	if err := rt.recordAgentAssignment(task, q, run, ev, workspace, secrets); err == nil {
		t.Fatal("duplicate identity changed original brief")
	}
}

func TestContextReadHasHardByteBudgetAndDoesNotDecodeOtherTasks(t *testing.T) {
	rt, task, _, session := contextFixture(t)
	other := testTask(t, rt.store, testProject(t, rt.store), "backend")
	mutateTask(t, rt.store, task.ID, func(t *Task) {
		for i := 0; i < 30; i++ {
			t.Commands = append(t.Commands, CommandObservation{ID: id("command"), RunID: "current_run", ThreadID: "root", Command: "search route-marker", Output: strings.Repeat("large-evidence-marker", 2000)})
		}
	})
	if err := rt.store.transaction(func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE records SET body=json_set(body,'$.command_observations','foreign-private-marker') WHERE id=?", other.ID)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.store.CreateIntel(task.ProjectID, task.ID, "token", "target-token-must-not-be-auto-inlined", "credential source"); err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{2048, 4096, 8192} {
		raw, err := rt.readTaskContext(session, taskContextRequest{Query: "route-marker", Strategy: "relevant", MaxBytes: budget, Limit: 32})
		if err != nil || len(raw) > budget || strings.Contains(string(raw), "foreign-private-marker") || strings.Contains(string(raw), "target-token-must-not-be-auto-inlined") {
			t.Fatal(len(raw), string(raw), err)
		}
	}
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, _ := rt.issueIntelSession(task.ProjectID, task.ID, task.ID+"_backend", "current_run", newSecretSet())
	w := intelRequest(t, mux, "127.0.0.1:42", token, "/api/internal/context/read", map[string]any{"query": "x", "task_id": other.ID})
	if w.Code != 400 {
		t.Fatal("caller can choose a foreign task", w.Code, w.Body.String())
	}
}

func TestRuntimePersistsNativeAssignmentBeforeAChildFailure(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		if err := cb.Thread("root"); err != nil {
			return "", err
		}
		if err := cb.Subagent(agent.SubagentEvent{Kind: "started", ThreadID: "child", Role: "expert"}); err != nil {
			return "", err
		}
		if err := cb.Subagent(agent.SubagentEvent{Kind: "assignment", ThreadID: "child", ParentThreadID: "root", Role: "expert", AssignmentID: "call", Tool: "spawnAgent", Prompt: "inspect-specific-source-marker"}); err != nil {
			return "", err
		}
		if err := cb.Subagent(agent.SubagentEvent{Kind: "turn", ThreadID: "child", Status: "failed"}); err != nil {
			return "", err
		}
		return `{"summary":"派发未完成，材料已保留","steps":[],"dynamic_validation":{"status":"blocked","detail":"子线程失败"},"findings":[],"resume_note":"仅保留失败记录供恢复，未认定已覆盖"}`, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	if err := s.transaction(func(tx *sql.Tx) error {
		items, e := taskAssignmentsTx(tx, task.ID)
		if e != nil {
			return e
		}
		if len(items) != 1 {
			t.Fatal(items)
		}
		raw, _ := json.Marshal(items)
		if !strings.Contains(string(raw), "inspect-specific-source-marker") || filepath.IsAbs(items[0].Path) {
			t.Fatal(string(raw))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
