package platform

import (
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

func TestTaskPolicyVersionsFreezeAtAdmissionAndKeepHistory(t *testing.T) {
	s := testStore(t)
	task := testTask(t, s, testProject(t, s), "backend")
	first, err := s.TaskGuardPolicy(task.ID)
	if err != nil || first.Source != "system_default" || first.Revision != 1 {
		t.Fatal(first, err)
	}
	var input GuardPolicyUpdate
	_ = json.Unmarshal([]byte(`{"revision":1,"server":{"blocked_methods":["DELETE"]}}`), &input)
	second, err := s.UpdateTaskGuardPolicy(task.ID, input)
	if err != nil || second.Revision != 2 || second.Source != "user" || !second.Server.BlockMassProbing || second.BlocksMethod("PATCH") {
		t.Fatal(second, err)
	}
	if _, err = s.UpdateTaskGuardPolicy(task.ID, input); err == nil {
		t.Fatal("stale policy update accepted")
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		history, err := list[guard.PolicySnapshot](tx, "task_guard_policy")
		if err != nil {
			return err
		}
		if len(history) != 2 {
			t.Fatal("policy history lost", history)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	input.Revision = 2
	if _, err = s.UpdateTaskGuardPolicy(task.ID, input); err == nil {
		t.Fatal("active agent policy could be loosened")
	}
	stored, _ := s.TaskGuardPolicy(task.ID)
	if stored.Digest != second.Digest {
		t.Fatal("rejected edit changed policy")
	}
}

func TestLegacyTaskPolicyReadIsCompatibleAndDoesNotRewriteTask(t *testing.T) {
	s := testStore(t)
	task := testTask(t, s, testProject(t, s), "backend")
	mutateTask(t, s, task.ID, func(task *Task) { task.GuardPolicy = nil })
	policy, err := s.TaskGuardPolicy(task.ID)
	if err != nil || policy.Source != "legacy_default" || !policy.BlocksMethod("PUT") {
		t.Fatal(policy, err)
	}
	stored, _ := s.Task(task.ID)
	if stored.GuardPolicy != nil {
		t.Fatal("GET rewrote legacy task")
	}
	h := testHandler(t, s)
	response := call(h, "GET", "/api/tasks/"+task.ID+"/guard-policy", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body)
	}
	if _, err = s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyPromptPreparationAndCompactionUseSameSnapshot(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	var input GuardPolicyUpdate
	_ = json.Unmarshal([]byte(`{"revision":1,"server":{"blocked_methods":["DELETE"]}}`), &input)
	policy, err := s.UpdateTaskGuardPolicy(task.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	task, _ = s.Task(task.ID)
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	spec, _, err := rt.prepare(task, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !spec.RequireToolGuard || !strings.Contains(spec.System, policy.Digest) || !strings.Contains(spec.System, "禁止 HTTP 方法=DELETE") {
		t.Fatal("startup prompt used different policy")
	}
	raw, err := os.ReadFile(filepath.Join(spec.Workspace, "task-guard-policy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var copied guard.PolicySnapshot
	if json.Unmarshal(raw, &copied) != nil || copied.Digest != policy.Digest {
		t.Fatal("task snapshot mismatch")
	}
	for _, budget := range []int{2048, 8192} {
		text := buildCompactionDigest(Project{}, task, task.ID, "backend", nil, true, budget)
		if !strings.Contains(text, policy.Digest) || strings.Contains(text, "无 adb、无 root") {
			t.Fatal("compaction restored stale rules", text)
		}
	}
	for _, role := range spec.Roles {
		if !strings.Contains(role.Instructions, policy.Digest) {
			t.Fatal("child role lost policy", role.ID)
		}
	}
}

func TestUnifiedHostToolGuardRecordsVersionAndLeavesDeviceAndArtifactsAvailable(t *testing.T) {
	g, s, task, _ := guardFixture(t, nil)
	for index, request := range []agent.ToolUseRequest{
		{Tool: "workspace_write", Arguments: json.RawMessage(`{"path":"report.md","content":"DELETE FROM; curl -X PATCH"}`)},
		{Tool: "baiz_intel__device_launch", Server: "baiz_intel", RemoteTool: "device_launch", Platform: true, Arguments: json.RawMessage(`{}`)},
		{Tool: "external__request", Server: "external", RemoteTool: "request", Arguments: json.RawMessage(`{"method":"PATCH","url":"https://api.baiz.test/profile"}`)},
		{Tool: "external__request", Server: "external", RemoteTool: "request", Arguments: json.RawMessage(`{"method":"GET","url":"https://outside.invalid/profile"}`)},
	} {
		request.TaskID = task.ID
		request.CallID = string(rune('a' + index))
		request.ThreadID = "child"
		decision, err := g.beforeTool(context.Background(), request)
		if err != nil || decision.Allow != (index < 2) {
			t.Fatal(index, decision, err)
		}
		if decision.PolicyDigest != task.GuardPolicy.Digest {
			t.Fatal("audit policy mismatch", decision)
		}
	}
	history := readGuardLog(t, filepath.Join(s.Root, "guard", task.ProjectID, task.ID, g.queueID+".jsonl"))
	if len(history) != 4 {
		t.Fatal("some tools escaped auditing", history)
	}
	for _, row := range history {
		if row.Origin != "platform_guard" || row.PolicyRevision != 1 || row.InputSHA256 == "" || row.InputPath == "" {
			t.Fatal(row)
		}
		if _, err := os.Stat(filepath.Join(s.Root, row.InputPath)); err != nil {
			t.Fatal("raw inputs lost", err)
		}
	}
	if history[2].ExecutionStatus != "not_executed" || history[3].Rule != "out_of_scope" {
		t.Fatal(history)
	}
}
