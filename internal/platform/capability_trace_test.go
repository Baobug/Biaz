package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func TestSkillLoadRecordsOnlyFrozenCurrentPhaseAndRejectsEndedRun(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	mutateTask(t, s, task.ID, func(task *Task) {
		task.Runtime.Skills = []RuntimeItem{{ID: "frozen-skill", Name: "冻结技能", Content: "仅当前快照的指令"}}
	})
	task, _ = s.Task(task.ID)
	if len(task.Runtime.Skills) == 0 {
		t.Fatal("fixture has no frozen skills")
	}
	skill := task.Runtime.Skills[0]
	q := QueueEntry{ID: "skill-queue", TaskID: task.ID, ProjectID: task.ProjectID, Module: "backend", Status: "running"}
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, moduleQueueKind, q.ID, q) }); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, session := rt.issueIntelSession(task.ProjectID, task.ID, q.ID, "actual-run", newSecretSet())
	defer rt.revokeIntelSession(session)
	request := func(body map[string]any) int {
		return intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/work/skill_load", body).Code
	}
	if code := request(map[string]any{"id": "not-in-snapshot"}); code != 404 {
		t.Fatal("non-snapshot skill accepted", code)
	}
	if code := request(map[string]any{"id": skill.ID, "node_id": "another-task-node"}); code != 400 {
		t.Fatal("foreign node accepted", code)
	}
	w := intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/work/skill_load", map[string]any{"id": skill.ID, "reason": "检查当前入口"})
	var reply struct {
		Content string `json:"content"`
		TraceID string `json:"trace_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != 200 || reply.Content != skill.Content || reply.TraceID == "" {
		t.Fatal(w.Code, err, w.Body)
	}
	saved, _ := s.Task(task.ID)
	if len(saved.CapabilityUses) != 1 || saved.CapabilityUses[0].Status != "loaded" || saved.CapabilityUses[0].RunID != "actual-run" || !strings.Contains(saved.Events[len(saved.Events)-1].Message, skill.Name) {
		t.Fatal("loaded trace missing or overstated", saved.CapabilityUses)
	}
	mutateTask(t, s, task.ID, func(task *Task) {
		for i := 0; i < 500; i++ {
			task.CapabilityUses = append(task.CapabilityUses, CapabilityUse{ID: fmt.Sprintf("historical_%d", i), Kind: "skill", Status: "loaded"})
		}
	})
	if code := request(map[string]any{"id": skill.ID}); code != 200 {
		t.Fatal("history count revoked skill access", code)
	}
	saved, _ = s.Task(task.ID)
	if len(saved.CapabilityUses) != 502 {
		t.Fatal("new skill trace lost after large history", len(saved.CapabilityUses))
	}
	q.Status = "paused"
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, moduleQueueKind, q.ID, q) }); err != nil {
		t.Fatal(err)
	}
	if code := request(map[string]any{"id": skill.ID}); code != 409 {
		t.Fatal("paused run accepted", code)
	}
	rt.revokeIntelSession(session)
	if code := request(map[string]any{"id": skill.ID}); code != 401 {
		t.Fatal("revoked session accepted", code)
	}
}

func TestLateSubagentCompletionAndRunningRootThreadRemainObservable(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	mutateTask(t, s, task.ID, func(task *Task) {
		task.Runtime.Agent = RuntimeItem{ID: "lead", Name: "主 Agent"}
	})
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		if err := cb.Thread("live-root"); err != nil {
			return "", err
		}
		live, _ := s.Task(task.ID)
		if len(live.CapabilityUses) == 0 || live.CapabilityUses[0].ThreadID != "live-root" || live.CapabilityUses[0].Status != "running" {
			t.Fatal("root has no thread while running", live.CapabilityUses)
		}
		if err := cb.Subagent(agent.SubagentEvent{Kind: "started", ThreadID: "child", ParentThreadID: "live-root", Role: "expert"}); err != nil {
			return "", err
		}
		for i := 0; i < 105; i++ {
			if err := cb.Subagent(agent.SubagentEvent{Kind: "message", ThreadID: "child", Text: "progress"}); err != nil {
				return "", err
			}
		}
		if err := cb.Subagent(agent.SubagentEvent{Kind: "turn", ThreadID: "child", Status: "completed"}); err != nil {
			return "", err
		}
		return `{"summary":"完成","steps":[],"dynamic_validation":{"status":"blocked","detail":"未验证"},"findings":[]}`, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, _ := s.Task(task.ID)
	for _, use := range after.CapabilityUses {
		if use.Source == "native_agent" && (use.Status != "completed" || use.ParentThreadID != "live-root") {
			t.Fatal("late completion was lost", use)
		}
	}
}

func TestNativeRoleUsesActualThreadAndHistoricalRecoveryIsIdempotent(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	task.Runtime.Agent = RuntimeItem{ID: "frozen-lead", Name: "实际主角色"}
	run := RuntimeRun{ID: "real-run", TaskID: task.ID, ProjectID: task.ProjectID, Module: "backend", AgentID: task.Runtime.Agent.ID, AgentName: task.Runtime.Agent.Name, ThreadID: "real-thread", Status: "completed", CreatedAt: now(), UpdatedAt: now()}
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "runtime_run", run.ID, run) }); err != nil {
		t.Fatal(err)
	}
	s.recoverCapabilityHistory()
	s.recoverCapabilityHistory()
	task, _ = s.Task(task.ID)
	if len(task.CapabilityUses) != 1 || task.CapabilityUses[0].Source != "execution_history" {
		t.Fatal(task.CapabilityUses)
	}
	bundle := &RuntimeBundle{Subagents: []RuntimeItem{{ID: "expert", Name: "专项专家"}}}
	recordSubagentRole(&task, run, agent.SubagentEvent{Kind: "message", ThreadID: "child", Role: "expert"}, bundle)
	if len(task.CapabilityUses) != 1 {
		t.Fatal("message invented a role run")
	}
	recordSubagentRole(&task, run, agent.SubagentEvent{Kind: "started", ThreadID: "child", ParentThreadID: "real-thread", Role: "expert"}, bundle)
	recordSubagentRole(&task, run, agent.SubagentEvent{Kind: "turn", ThreadID: "child", Status: "completed"}, bundle)
	if len(task.CapabilityUses) != 2 || task.CapabilityUses[1].Name != "专项专家" || task.CapabilityUses[1].CapabilityID != "expert" || task.CapabilityUses[1].Status != "completed" {
		t.Fatal(task.CapabilityUses)
	}
	if task.CapabilityUses[1].ParentThreadID != "real-thread" {
		t.Fatal("completion lost parent thread", task.CapabilityUses)
	}
	recordSubagentRole(&task, run, agent.SubagentEvent{Kind: "started", ThreadID: "grandchild", ParentThreadID: "child", Role: "expert"}, bundle)
	if task.CapabilityUses[2].ParentThreadID != "child" {
		t.Fatal("nested agent lost its actual caller", task.CapabilityUses)
	}
}
