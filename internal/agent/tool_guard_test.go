package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
)

func TestUnifiedGuardRunsBeforeEveryToolWithoutHidingDefinitions(t *testing.T) {
	for _, name := range []string{"shell", "workspace_write", "external__request", "baiz_intel__device_ui_action"} {
		t.Run(name, func(t *testing.T) {
			var seen ToolUseRequest
			executed, blocked := 0, 0
			e := &engine{spec: Spec{TaskID: "task", Workspace: t.TempDir(), RequireToolGuard: true}, state: contract.State{ID: "child", TurnID: "turn"}, tools: map[string]runtimeTool{}, toolSources: map[string]toolSource{}}
			e.tools[name] = runtimeTool{definition: contract.Tool{Name: name, Schema: tool.Object(map[string]any{"command": tool.String()})}, run: func(context.Context, contract.Call) (contract.ToolResult, error) {
				executed++
				return contract.ToolResult{}, nil
			}}
			if name == "external__request" {
				e.toolSources[name] = toolSource{Server: "external", Tool: "original_request"}
			}
			if name == "baiz_intel__device_ui_action" {
				e.toolSources[name] = toolSource{Server: "baiz_intel", Tool: "device_ui_action", Platform: true}
			}
			e.cb = Callbacks{BeforeTool: func(_ context.Context, r ToolUseRequest) (ApprovalDecision, error) {
				seen = r
				return ApprovalDecision{Reason: "synthetic denied", PolicyRevision: 3, Rule: "synthetic"}, nil
			}, Operation: func(op OperationObservation) error {
				if op.Status == "not_executed" {
					blocked++
				}
				return nil
			}}
			result, err := e.execute(context.Background(), contract.Call{ID: "call", Name: name, Arguments: json.RawMessage(`{"command":"fixture"}`)})
			if err != nil || !result.Error || executed != 0 || blocked != 1 || seen.Tool != name || seen.TaskID != "task" || seen.ThreadID != "child" || seen.CallID != "call" {
				t.Fatal(result, err, seen, executed, blocked)
			}
			var decision ApprovalDecision
			if json.Unmarshal([]byte(result.Text), &decision) != nil || decision.Origin != "platform_guard" || decision.Status != "not_executed" {
				t.Fatal(result.Text)
			}
			if len(e.allDefinitions()) != 1 {
				t.Fatal("guard removed a tool from discovery")
			}
		})
	}
}

func TestOrdinaryChildInheritsUnifiedToolGuardAndKeepsCatalog(t *testing.T) {
	var rootStep atomic.Int32
	provider := modelFunc(func(_ context.Context, request contract.Request, _ func(string) error) (contract.Response, error) {
		if strings.Contains(request.System, "CHILD_POLICY_V7") {
			for _, message := range request.Messages {
				if message.Role == "tool" && message.CallID == "child-write" {
					if !strings.Contains(message.Text, "platform_guard") {
						t.Error("child lost guard result")
					}
					return contract.Response{Text: "child recorded platform refusal"}, nil
				}
			}
			found := false
			for _, definition := range request.Tools {
				if definition.Name == "workspace_write" {
					found = true
				}
			}
			if !found {
				t.Error("policy hid tool from child catalog")
			}
			return contract.Response{Calls: []contract.Call{{ID: "child-write", Name: "workspace_write", Arguments: json.RawMessage(`{"path":"must-not-exist","content":"fixture"}`)}}}, nil
		}
		switch rootStep.Add(1) {
		case 1:
			return contract.Response{Calls: []contract.Call{{ID: "spawn", Name: "agent_spawn", Arguments: json.RawMessage(`{"role":"child","prompt":"verify guard inheritance","fork_context":false}`)}}}, nil
		case 2:
			for _, message := range request.Messages {
				if message.Role == "tool" && message.CallID == "spawn" {
					raw, _ := json.Marshal(map[string]string{"id": message.Text})
					return contract.Response{Calls: []contract.Call{{ID: "wait", Name: "agent_wait", Arguments: raw}}}, nil
				}
			}
			t.Error("spawn result missing")
		}
		return contract.Response{Text: "root complete"}, nil
	})
	spec := testSpec(t, provider)
	spec.TaskID = "task"
	spec.RequireToolGuard = true
	spec.MaxDepth = -1
	spec.Roles = []Role{{ID: "child", Name: "child", Instructions: "CHILD_POLICY_V7"}}
	var mu sync.Mutex
	var denied ToolUseRequest
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := Run(ctx, spec, Callbacks{BeforeTool: func(_ context.Context, request ToolUseRequest) (ApprovalDecision, error) {
		if request.Tool == "workspace_write" {
			mu.Lock()
			denied = request
			mu.Unlock()
			return ApprovalDecision{Reason: "policy v7 denied", PolicyRevision: 7}, nil
		}
		return ApprovalDecision{Allow: true, PolicyRevision: 7}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if denied.TaskID != "task" || denied.ThreadID == "" || denied.ThreadID == spec.ThreadID {
		t.Fatal("child callback identity lost", denied)
	}
	if _, err = os.Stat(filepath.Join(spec.Workspace, "must-not-exist")); !os.IsNotExist(err) {
		t.Fatal("child bypassed parent guard", err)
	}
}

func TestRequiredUnifiedGuardFailsClosedWhenCallbackIsMissing(t *testing.T) {
	executed := false
	e := &engine{spec: Spec{RequireToolGuard: true}, tools: map[string]runtimeTool{"workspace_write": {definition: contract.Tool{Schema: tool.Object(map[string]any{})}, run: func(context.Context, contract.Call) (contract.ToolResult, error) {
		executed = true
		return contract.ToolResult{}, nil
	}}}}
	result, err := e.execute(context.Background(), contract.Call{Name: "workspace_write", Arguments: json.RawMessage(`{}`)})
	if err != nil || !result.Error || executed {
		t.Fatal("missing guard executed tool", result, err)
	}
}
