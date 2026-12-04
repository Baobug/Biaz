package agent

import (
	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
	"baiz/internal/storage"
	"context"
	"encoding/json"
	"fmt"
	"time"
)

func (e *engine) restoreChildren() error {
	states, err := e.store.ListChildren(e.state.ID)
	if err != nil {
		return err
	}
	e.team.mu.Lock()
	defer e.team.mu.Unlock()
	for _, state := range states {
		if state.ParentID != e.state.ID || e.team.children[state.ID] != nil {
			continue
		}
		full, err := e.store.Load(state.ID)
		if err != nil {
			return err
		}
		c := &child{id: state.ID, parent: state.ParentID, role: state.RoleID, generation: state.Generation, done: make(chan struct{}), cancel: func() {}}
		for i := len(full.Messages) - 1; i >= 0; i-- {
			if full.Messages[i].Role == "assistant" {
				c.result = full.Messages[i].Text
				break
			}
		}
		if full.Phase != "completed" {
			c.err = fmt.Errorf("child interrupted; use agent_resume after reconciling unknown tools")
		}
		c.delivered.Store(e.state.Delivered[c.id] >= c.generation)
		close(c.done)
		e.team.children[c.id] = c
	}
	return nil
}
func (e *engine) launchChild(ctx context.Context, id, roleID, prompt, assignment string, generation int64) (contract.ToolResult, error) {
	var role *Role
	for i := range e.spec.Roles {
		if e.spec.Roles[i].ID == roleID {
			role = &e.spec.Roles[i]
			break
		}
	}
	if role == nil {
		return contract.ToolResult{}, fmt.Errorf("unknown agent role")
	}
	childCtx, cancel := context.WithCancel(ctx)
	parent := e.state.ID
	c := &child{id: id, parent: parent, role: roleID, generation: generation, done: make(chan struct{}), cancel: cancel}
	e.team.mu.Lock()
	if old := e.team.children[id]; old != nil {
		select {
		case <-old.done:
		default:
			e.team.mu.Unlock()
			cancel()
			return contract.ToolResult{}, fmt.Errorf("agent is still running")
		}
	} else if activeChildCount(e.team.children) >= 64 {
		e.team.mu.Unlock()
		cancel()
		return contract.ToolResult{}, fmt.Errorf("agent queue capacity reached")
	}
	e.team.children[id] = c
	e.team.mu.Unlock()
	emit := func(kind, status, text string) error {
		if e.cb.Subagent == nil {
			return nil
		}
		return e.cb.Subagent(SubagentEvent{AssignmentID: assignment, Prompt: prompt, Tool: "agent_spawn", ThreadID: id, ParentThreadID: parent, Role: roleID, Kind: kind, Status: status, Text: text})
	}
	if err := emit("assignment", "running", ""); err != nil {
		c.err = err
		cancel()
		close(c.done)
		return contract.ToolResult{}, err
	}
	if err := emit("started", "running", ""); err != nil {
		c.err = err
		cancel()
		close(c.done)
		return contract.ToolResult{}, err
	}
	spec := e.spec
	spec.onActivity = e.touch
	spec.ThreadID = id
	spec.RoleID = roleID
	spec.AssignmentID = assignment
	spec.ParentID = parent
	spec.TraceID = e.state.TraceID
	spec.Prompt = prompt
	spec.System = role.Instructions
	spec.Depth++
	callbacks := e.cb
	callbacks.Thread = nil
	if !e.team.life.Go(func(_ context.Context) {
		defer close(c.done)
		defer cancel()
		c.result, c.err = run(childCtx, spec, callbacks, e.team)
		status := "completed"
		if c.err != nil {
			status = "failed"
			if childCtx.Err() != nil {
				status = "cancelled"
			}
		}
		if err := emit("turn", status, c.result); err != nil && c.err == nil {
			c.err = err
		}
	}) {
		c.err = context.Canceled
		cancel()
		close(c.done)
		return contract.ToolResult{}, context.Canceled
	}
	return contract.ToolResult{Text: id}, nil
}
func (e *engine) registerAgents(add func(string, string, map[string]any, bool, bool, func(context.Context, contract.Call) (contract.ToolResult, error))) {
	canSpawn := len(e.spec.Roles) > 0 && (e.spec.MaxDepth < 0 || e.spec.Depth < e.spec.MaxDepth)
	catalog := ""
	for _, r := range e.spec.Roles {
		catalog += r.ID + ": " + r.Name + "\n"
	}
	if canSpawn {
		add("agent_spawn", "派发独立子Agent，使用简报与证据引用，不复制父历史。可选角色：\n"+catalog, tool.Object(map[string]any{"role": tool.String(), "prompt": tool.String(), "fork_context": map[string]any{"type": "boolean", "const": false}}, "role", "prompt"), false, true, func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
			var a struct{ Role, Prompt string }
			json.Unmarshal(call.Arguments, &a)
			return e.launchChild(ctx, contract.ID("session"), a.Role, a.Prompt, call.ID, 1)
		})
	}
	add("agent_resume", "恢复本会话已经创建的子Agent，保留其历史。未知工具结果需先人工核对。", tool.Object(map[string]any{"id": tool.String(), "prompt": tool.String()}, "id", "prompt"), false, true, func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		if !canSpawn {
			return contract.ToolResult{}, fmt.Errorf("no agent roles available or explicit delegation depth reached")
		}
		var a struct{ ID, Prompt string }
		json.Unmarshal(call.Arguments, &a)
		e.team.mu.Lock()
		c := e.team.children[a.ID]
		e.team.mu.Unlock()
		if c == nil || c.parent != e.state.ID {
			return contract.ToolResult{}, fmt.Errorf("agent is not a child of this session")
		}
		return e.launchChild(ctx, c.id, c.role, a.Prompt, call.ID, c.generation+1)
	})
	add("agent_wait", "等待本会话的子Agent，返回其结果；超时不取消。", tool.Object(map[string]any{"id": tool.String(), "timeout_seconds": map[string]any{"type": "integer"}}, "id"), true, true, func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		var a struct {
			ID      string
			Timeout int `json:"timeout_seconds"`
		}
		json.Unmarshal(call.Arguments, &a)
		e.team.mu.Lock()
		c := e.team.children[a.ID]
		e.team.mu.Unlock()
		if c == nil || c.parent != e.state.ID {
			return contract.ToolResult{}, fmt.Errorf("unknown child agent")
		}
		if a.Timeout <= 0 {
			a.Timeout = 30
		}
		select {
		case <-ctx.Done():
			return contract.ToolResult{}, ctx.Err()
		case <-time.After(time.Duration(min(60, a.Timeout)) * time.Second):
			return contract.ToolResult{Text: "still running"}, nil
		case <-c.done:
			c.delivered.Store(true)
			e.state.Delivered[c.id] = c.generation
			if c.err != nil {
				return contract.ToolResult{Text: c.result + "\n" + c.err.Error(), Error: true}, nil
			}
			return contract.ToolResult{Text: c.result}, nil
		}
	})
	add("agent_stop", "取消指定子Agent并保留产物。", tool.Object(map[string]any{"id": tool.String()}, "id"), false, true, func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		var a struct{ ID string }
		json.Unmarshal(call.Arguments, &a)
		e.team.mu.Lock()
		c := e.team.children[a.ID]
		e.team.mu.Unlock()
		if c == nil || c.parent != e.state.ID {
			return contract.ToolResult{}, fmt.Errorf("unknown child agent")
		}
		c.cancel()
		return contract.ToolResult{Text: "stop requested"}, nil
	})
	add("agent_send", "将补充信息持久投递给子Agent，在完整工具批次后消费。", tool.Object(map[string]any{"id": tool.String(), "message": tool.String()}, "id", "message"), false, true, func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		var a struct{ ID, Message string }
		json.Unmarshal(call.Arguments, &a)
		e.team.mu.Lock()
		c := e.team.children[a.ID]
		e.team.mu.Unlock()
		if c == nil || c.parent != e.state.ID {
			return contract.ToolResult{}, fmt.Errorf("unknown child agent")
		}
		select {
		case <-c.done:
			return contract.ToolResult{}, fmt.Errorf("agent finished; use agent_resume")
		default:
		}
		db, err := storage.Open(e.spec.Database)
		if err != nil {
			return contract.ToolResult{}, err
		}
		defer db.Close()
		err = db.Enqueue(call.ID, a.ID, a.Message)
		return contract.ToolResult{Text: "message queued"}, err
	})
	add("agent_list", "列出本会话创建的子Agent，包括已保存的历史子会话。", tool.Object(map[string]any{}), true, true, func(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
		e.team.mu.Lock()
		defer e.team.mu.Unlock()
		list := []map[string]string{}
		for _, c := range e.team.children {
			if c.parent != e.state.ID {
				continue
			}
			state := "running"
			select {
			case <-c.done:
				state = "completed"
				if c.err != nil {
					state = "interrupted"
				}
			default:
			}
			list = append(list, map[string]string{"id": c.id, "role": c.role, "status": state})
		}
		raw, _ := json.Marshal(list)
		return contract.ToolResult{Text: string(raw)}, nil
	})
}

func activeChildCount(children map[string]*child) int {
	n := 0
	for _, c := range children {
		select {
		case <-c.done:
		default:
			n++
		}
	}
	return n
}
