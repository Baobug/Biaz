package agent

import (
	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
	"baiz/internal/execution"
	"baiz/internal/intelmcp"
	"baiz/internal/localtime"
	"baiz/internal/mcp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type runtimeTool struct {
	definition contract.Tool
	run        func(context.Context, contract.Call) (contract.ToolResult, error)
	control    bool
}

func (e *engine) add(t runtimeTool) error {
	if _, ok := e.tools[t.definition.Name]; ok {
		return fmt.Errorf("duplicate tool %s", t.definition.Name)
	}
	e.tools[t.definition.Name] = t
	return nil
}
func (e *engine) definitions() []contract.Tool {
	if e.spec.NoTools && e.spec.Snapshot != nil {
		return e.spec.Snapshot.Tools
	}
	loaded := map[string]bool{}
	for _, name := range e.state.LoadedTools {
		loaded[name] = true
	}
	// Prior calls must remain representable after a restart or compaction.
	for _, m := range e.state.Messages {
		for _, c := range m.Calls {
			loaded[c.Name] = true
		}
	}
	out := []contract.Tool{}
	for _, t := range e.allDefinitions() {
		if _, deferred := e.toolSources[t.Name]; !deferred || loaded[t.Name] {
			out = append(out, t)
		}
	}
	return out
}
func (e *engine) allDefinitions() []contract.Tool {
	out := []contract.Tool{}
	for _, t := range e.tools {
		out = append(out, t.definition)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func (e *engine) registerTools(ctx context.Context) (func(), error) {
	if e.spec.NoTools {
		return func() {}, e.recordToolCatalog(nil)
	}
	var clients []*mcp.Client
	cleanup := func() {
		for _, c := range clients {
			c.Close()
		}
	}
	root := e.spec.Workspace
	add := func(name, description string, schema map[string]any, read, control bool, fn func(context.Context, contract.Call) (contract.ToolResult, error)) {
		e.tools[name] = runtimeTool{contract.Tool{Name: name, Description: description, Schema: schema, ReadOnly: read, ConcurrentSafe: read}, fn, control}
	}
	e.registerFileTools(add)
	add("current_time", "返回当前北京时间（Asia/Shanghai）及带 +08:00 时区的标准时间。", tool.Object(map[string]any{}), true, false, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		return jsonTool(map[string]string{"timezone": "Asia/Shanghai", "time": time.Now().In(localtime.Beijing).Format(time.RFC3339), "display": localtime.Display(time.Now().Format(time.RFC3339))})
	})
	add("shell", "在任务工作区运行Shell命令。支持rg/文件处理/已安装工具；默认120秒，最多600秒，保留完整输出文件。", tool.Object(map[string]any{"command": tool.String(), "timeout_seconds": map[string]any{"type": "integer"}, "max_output_tokens": map[string]any{"type": "integer", "minimum": 1, "maximum": 20000}}, "command"), false, false, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var a struct {
			Command         string
			Timeout         int `json:"timeout_seconds"`
			MaxOutputTokens int `json:"max_output_tokens"`
		}
		json.Unmarshal(c.Arguments, &a)
		if a.Timeout <= 0 {
			a.Timeout = 120
		}
		tctx, cancel := context.WithTimeout(ctx, time.Duration(min(a.Timeout, 600))*time.Second)
		defer cancel()
		text, code, err := execution.Shell(tctx, root, a.Command, e.spec.Env, e.state.ID+"-"+c.ID)
		if e.cb.Command != nil {
			if ce := e.cb.Command(CommandObservation{ID: c.ID, ThreadID: e.state.ID, Command: a.Command, CWD: root, Output: text, ExitCode: &code}); ce != nil {
				return contract.ToolResult{}, ce
			}
		}
		if ctx.Err() != nil {
			return contract.ToolResult{}, ctx.Err()
		}
		if a.MaxOutputTokens <= 0 {
			a.MaxOutputTokens = 2000
		}
		if limit := a.MaxOutputTokens * 4; len(text) > limit {
			footer := ""
			if at := strings.LastIndex(text, "\n[完整输出:"); at >= 0 {
				footer = text[at:]
			}
			text = strings.ToValidUTF8(text[:limit], "") + "\n[输出预览已按 max_output_tokens 缩短]" + footer
		}
		return contract.ToolResult{Text: text, Error: err != nil}, nil
	})
	add("session_history", "读取当前会话持久化事件，每次最多500条，返回正文有界摘要。", tool.Object(map[string]any{"after": map[string]any{"type": "integer"}, "query": tool.String()}), true, false, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var a struct {
			After int64
			Query string
		}
		json.Unmarshal(c.Arguments, &a)
		events, err := e.store.SearchEvents(e.state.ID, a.Query, a.After)
		if err != nil {
			return contract.ToolResult{}, err
		}
		raw, _ := json.Marshal(events)
		return contract.ToolResult{Text: string(raw)}, nil
	})
	add("skill_read", "按技能ID加载任务目录中的SKILL.md正文。", tool.Object(map[string]any{"id": tool.String()}, "id"), true, false, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var a struct{ ID string }
		json.Unmarshal(c.Arguments, &a)
		if !identifier.MatchString(a.ID) {
			return contract.ToolResult{}, fmt.Errorf("invalid skill id")
		}
		p, err := execution.Path(root, filepath.Join(".agents", "skills", a.ID, "SKILL.md"))
		if err != nil {
			return contract.ToolResult{}, err
		}
		raw, err := os.ReadFile(p)
		return contract.ToolResult{Text: string(raw)}, err
	})
	e.registerWebTools(add)
	e.registerAgents(add)
	e.registerDiscovery(add)
	e.registerContextRead(add)
	catalogs := []mcpCatalog{}
	for _, server := range e.spec.Servers {
		var client *mcp.Client
		var err error
		switch server.Transport {
		case "inprocess":
			a, b := net.Pipe()
			serverCtx, cancel := context.WithCancel(ctx)
			client = mcp.Attach(a, a, func() { cancel(); a.Close(); b.Close() })
			go func() {
				defer b.Close()
				_ = intelmcp.ServeConfigured(serverCtx, b, b, server.URL, server.Token, (strings.Contains(strings.Join(server.Env, "\n"), "BAIZ_GUARD_AUDITOR_ENABLED=1") || strings.Contains(strings.Join(server.Env, "\n"), "BAIZ2_GUARD_AUDITOR_ENABLED=1")))
			}()
		case "stdio":
			client, err = mcp.Stdio(ctx, server.Command, server.Args, server.Env, root)
		case "http", "streamable_http", "sse":
			client = mcp.HTTP(server.URL, server.Token)
		default:
			err = fmt.Errorf("unsupported MCP transport %q", server.Transport)
		}
		if err == nil {
			initctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			err = client.Init(initctx)
			cancel()
		}
		var loaded []runtimeTool
		if err == nil {
			loaded, err = e.loadMCPTools(ctx, server, client)
		}
		if err != nil {
			if client != nil {
				client.Close()
			}
			if server.Optional {
				catalogs = append(catalogs, mcpCatalog{ID: server.ID, Status: "unavailable", Reason: "连接或工具目录读取失败，未进行角色权限过滤"})
				continue
			}
			cleanup()
			return nil, fmt.Errorf("MCP %s: %w", server.ID, err)
		}
		clients = append(clients, client)
		for _, t := range loaded {
			if err = e.add(t); err != nil {
				cleanup()
				return nil, err
			}
		}
		catalogs = append(catalogs, mcpCatalog{ID: server.ID, Status: "ready", Tools: len(loaded)})
	}
	if err := e.recordToolCatalog(catalogs); err != nil {
		cleanup()
		return nil, err
	}

	return cleanup, nil
}
func (e *engine) execute(ctx context.Context, call contract.Call) (contract.ToolResult, error) {
	t, ok := e.tools[call.Name]
	if !ok {
		return contract.ToolResult{Text: "unknown tool: " + call.Name, Error: true}, nil
	}
	if err := tool.Validate(t.definition.Schema, call.Arguments); err != nil {
		return contract.ToolResult{Text: err.Error(), Error: true}, nil
	}
	if !e.spec.GuardDisabled && (e.cb.BeforeTool != nil || e.spec.RequireToolGuard) {
		decision := ApprovalDecision{Origin: "platform_guard", Rule: "guard_unavailable", Reason: "统一工具护栏未配置", Status: "not_executed"}
		if e.cb.BeforeTool != nil {
			source := e.toolSources[call.Name]
			value, err := e.cb.BeforeTool(ctx, ToolUseRequest{Tool: call.Name, Server: source.Server, RemoteTool: source.Tool, Platform: source.Platform, Arguments: append(json.RawMessage{}, call.Arguments...), TaskID: e.spec.TaskID, ThreadID: e.state.ID, TurnID: e.state.TurnID, CallID: call.ID, CWD: e.spec.Workspace})
			if err == nil {
				decision = value
			} else {
				if ctx.Err() != nil {
					return contract.ToolResult{}, ctx.Err()
				}
				decision.Reason = "统一护栏不可用：" + err.Error()
			}
		}
		if !decision.Allow {
			decision.Origin, decision.Status = "platform_guard", "not_executed"
			raw, _ := json.Marshal(decision)
			if e.cb.Operation != nil {
				if err := e.cb.Operation(OperationObservation{ID: call.ID, ThreadID: e.state.ID, Type: "dynamicToolCall", Phase: "blocked", Status: "not_executed", Tool: call.Name, Server: e.toolSources[call.Name].Server, Arguments: call.Arguments, Error: raw, CWD: e.spec.Workspace}); err != nil {
					return contract.ToolResult{}, err
				}
			}
			return contract.ToolResult{Text: string(raw), Error: true}, nil
		}
	} else if call.Name == "shell" && !e.spec.GuardDisabled {
		var a struct{ Command string }
		json.Unmarshal(call.Arguments, &a)
		if e.cb.Approve == nil {
			return contract.ToolResult{Text: "shell requires configured guard", Error: true}, nil
		}
		decision, err := e.cb.Approve(ApprovalRequest{Kind: "command", CommandKind: "command", ThreadID: e.state.ID, TurnID: e.state.TurnID, ItemID: call.ID, Command: a.Command, CWD: e.spec.Workspace})
		if err != nil {
			return contract.ToolResult{}, err
		}
		if !decision.Allow {
			return contract.ToolResult{Text: decision.Reason, Error: true}, nil
		}
	}
	var release func()
	var err error
	if !t.control {
		pool := e.team.writes
		if t.definition.ReadOnly && t.definition.ConcurrentSafe {
			pool = e.team.reads
		}
		release, err = pool.Acquire(ctx)
		if err != nil {
			return contract.ToolResult{}, err
		}
		defer release()
		releaseResource, resourceErr := e.team.resources.Acquire(ctx, t.definition.ReadOnly && t.definition.ConcurrentSafe)
		if resourceErr != nil {
			return contract.ToolResult{}, resourceErr
		}
		defer releaseResource()
	}
	e.state.Dispatching = call.ID
	if err = e.store.Commit(&e.state, "tool.started", call); err != nil {
		return contract.ToolResult{}, err
	}
	if e.cb.Operation != nil {
		if err = e.cb.Operation(OperationObservation{ID: call.ID, ThreadID: e.state.ID, Type: "dynamicToolCall", Phase: "started", Status: "running", Tool: call.Name, Server: e.toolSources[call.Name].Server, Arguments: call.Arguments, CWD: e.spec.Workspace}); err != nil {
			return contract.ToolResult{}, err
		}
	}
	result, err := t.run(ctx, call)
	if ctx.Err() != nil {
		return contract.ToolResult{}, ctx.Err()
	}
	if err != nil {
		if strings.Contains(call.Name, "__") && !t.definition.ReadOnly {
			return contract.ToolResult{}, &UnknownToolOutcomeError{Detail: "MCP result unknown; reconciliation required", Cause: err}
		}
		result = contract.ToolResult{Text: err.Error(), Error: true}
	}
	if len(result.Text) > 32<<10 {
		path := filepath.Join("artifacts", "tool-results", e.state.ID+"-"+call.ID+".txt")
		if err := execution.Write(e.spec.Workspace, path, []byte(result.Text)); err != nil {
			return contract.ToolResult{}, err
		}
		result.Text = result.Text[:32<<10] + "\n[完整工具输出: " + path + "]"
		result.Content = nil
	}
	if e.cb.Operation != nil {
		status := "completed"
		if result.Error {
			status = "failed"
		}
		if err = e.cb.Operation(OperationObservation{ID: call.ID, ThreadID: e.state.ID, Type: "dynamicToolCall", Phase: "completed", Status: status, Tool: call.Name, Server: e.toolSources[call.Name].Server, Arguments: call.Arguments, CWD: e.spec.Workspace}); err != nil {
			return contract.ToolResult{}, err
		}
	}
	return result, nil
}
