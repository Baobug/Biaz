package platform

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func TestTaskGuardChoiceDefaultAndDualDirectionPersistence(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	baseline := runtimeTask(t, s, p)
	if baseline.Runtime.Selection.GuardEnabled == nil || !baseline.Runtime.Selection.guardEnabled() {
		t.Fatal("new tasks must explicitly default to guarded")
	}
	var legacy ExecutionSelection
	if err := json.Unmarshal([]byte(`{"provider_id":"test"}`), &legacy); err != nil || !legacy.guardEnabled() {
		t.Fatal("legacy snapshots must stay guarded", err)
	}
	for _, name := range []string{"server", "client"} {
		if _, err := s.SaveRuntime("agents", RuntimeInput{RuntimeItem: RuntimeItem{ID: name, Name: name, Enabled: true, Content: "合成审计角色"}}); err != nil {
			t.Fatal(err)
		}
	}
	off := false
	task, err := s.CreateTaskWithOptions(p.ID, "双方向无护栏", "both", baseline.Entry, baseline.Goal, TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test", AgentID: "server", ClientAgentID: "client", GuardEnabled: &off}})
	if err != nil {
		t.Fatal(err)
	}
	if task.Runtime.Selection.guardEnabled() || task.ClientRuntime == nil || task.ClientRuntime.Selection.guardEnabled() {
		t.Fatal("both direction snapshots must retain false")
	}
	if _, err = s.SetTaskGuard(task.ID, true); err != nil {
		t.Fatal(err)
	}
	task, err = s.SetTaskGuard(task.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	root := s.Root
	s.Close()
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task, err = s.Task(task.ID)
	if err != nil || task.Runtime.Selection.guardEnabled() || task.ClientRuntime.Selection.guardEnabled() {
		t.Fatal("guard choice lost on reopen", err)
	}
	if task.Runtime.Agent.ID != "server" || task.ClientRuntime.Agent.ID != "client" || task.Runtime.Selection.TimeoutSeconds != 0 {
		t.Fatal("guard edits changed the runtime snapshot")
	}
}

func TestTaskGuardHTTPValidatesAndFreezesAtQueueEntry(t *testing.T) {
	for _, enqueue := range []string{"start", "drag"} {
		t.Run(enqueue, func(t *testing.T) {
			s := testStore(t)
			task := runtimeTask(t, s, testProject(t, s))
			h := testHandler(t, s)
			path := "/api/tasks/" + task.ID + "/guard"
			for _, body := range []string{`{}`, `{"enabled":null}`, `{"enabled":"false"}`, `{"enabled":false,"other":true}`} {
				if w := call(h, "POST", path, body); w.Code != 400 {
					t.Fatalf("invalid body accepted: %s: %d %s", body, w.Code, w.Body.String())
				}
			}
			if w := call(h, "POST", path, `{"enabled":false}`); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if enqueue == "drag" {
				if _, err := s.EnqueueTask(task.ID, ""); err != nil {
					t.Fatal(err)
				}
			} else if _, err := s.Action(task.ID, "start"); err != nil {
				t.Fatal(err)
			}
			if w := call(h, "POST", path, `{"enabled":true}`); w.Code != 409 {
				t.Fatalf("queued guard can be changed: %d %s", w.Code, w.Body.String())
			}
			if _, err := s.Action(task.ID, "cancel"); err != nil {
				t.Fatal(err)
			}
			if w := call(h, "POST", path, `{"enabled":true}`); w.Code != 409 {
				t.Fatal("cancelled task must retain its guard choice")
			}
			if _, err := s.Action(task.ID, "resume"); err != nil {
				t.Fatal(err)
			}
			after, err := s.Task(task.ID)
			if err != nil || after.Runtime.Selection.guardEnabled() {
				t.Fatal("resume lost disabled guard", err)
			}
		})
	}
}

func TestRuntimeGuardAndCompactionFollowTaskChoice(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		name := "off"
		if enabled {
			name = "on"
		}
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			p := testProject(t, s)
			p = executionProject(t, s, p)
			task := runtimeTask(t, s, p)
			// Exercise the prepared role catalog as well as approval callbacks.
			for _, role := range []string{guardAuditorAgentID, "evidence"} {
				if _, err := s.SaveRuntime("agents", RuntimeInput{RuntimeItem: RuntimeItem{ID: role, Name: role, Enabled: true, Content: "合成只读专家"}}); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			task, err = s.CreateTaskWithOptions(p.ID, name, "backend", task.Entry, task.Goal, TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test", GuardEnabled: &enabled, TimeoutSeconds: 30}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "token", Value: "synthetic-intel-verbatim"}); err != nil {
				t.Fatal(err)
			}
			rt := NewRuntimeIntegration(s, "fake")
			defer rt.Close()
			rt.run = func(_ context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
				if spec.GuardDisabled == enabled || (cb.Approve != nil) != enabled {
					t.Error("guard switch did not reach actual execution")
				}
				for _, text := range []string{spec.System, nativeRoleText(spec, "evidence")} {
					if strings.Contains(text, "## 服务端护栏与审批") != enabled {
						t.Error("guard policy not propagated")
					}
				}
				if nativeRoleText(spec, guardAuditorAgentID) != "" {
					t.Error("auditor inherited execution privileges")
				}
				text, e := cb.Compacted("root")
				if e != nil || strings.Contains(text, "synthetic-intel-verbatim") || !strings.Contains(text, "intel_") || strings.Contains(text, "红线标准") != enabled {
					t.Error("wrong compaction injection", e, text)
				}
				before, _ := s.Task(task.ID)
				for _, ev := range before.Events {
					if ev.Kind == "agent_compaction" {
						t.Error("injection reported successful before server acknowledged it")
					}
				}
				if e := cb.Event("compaction_injected", ""); e != nil {
					return "", e
				}
				if enabled {
					decision, e := cb.Approve(agent.ApprovalRequest{Kind: "command", Command: "echo synthetic", CWD: spec.Workspace})
					if e != nil || !decision.Allow {
						t.Error("default guard path broken", e)
					}
				}
				return `{"summary":"合成执行","steps":[],"dynamic_validation":{"status":"blocked","detail":"未访问真实目标"},"findings":[]}`, nil
			}
			if _, err = s.Action(task.ID, "start"); err != nil {
				t.Fatal(err)
			}
			if err = s.Advance(); err != nil {
				t.Fatal(err)
			}
			rt.tick(context.Background())
			waitRuntime(t, rt)
			after, err := s.Task(task.ID)
			if err != nil || after.Status != "completed" {
				t.Fatal("execution failed", err, after.Status)
			}
			successEvents := 0
			for _, ev := range after.Events {
				if ev.Kind == "agent_compaction" {
					successEvents++
					if strings.Contains(ev.Message, "红线标准") != enabled || strings.Contains(ev.Message, "synthetic-intel-verbatim") {
						t.Error("incorrect compaction event", ev.Message)
					}
				}
				if !enabled && ev.Kind == "guard" {
					t.Error("disabled guard emitted audit events")
				}
			}
			if successEvents != 1 {
				t.Fatal("missing injection acknowledgement event", successEvents)
			}
			if !enabled {
				if _, err := os.Stat(filepath.Join(s.Root, "guard", p.ID, task.ID)); !os.IsNotExist(err) {
					t.Error("disabled guard wrote host audit", err)
				}
				for _, ev := range after.Evidence {
					if ev.Kind == "guard_audit" {
						t.Error("disabled guard produced audit evidence")
					}
				}
			}
		})
	}
}
