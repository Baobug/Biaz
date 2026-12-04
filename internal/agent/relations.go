package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	agentcontext "baiz/internal/agent/context"
	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
	"baiz/internal/execution"
)

func (e *engine) relationContext(ctx context.Context) (string, error) {
	source := e.cb.Relations
	if source == nil {
		source = e.spec.Relations
	}
	if source == nil {
		return "", nil
	}
	nodes, err := source(ctx)
	if err != nil {
		return "", err
	}
	raw, err := agentcontext.RelationBytes(nodes)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(raw)
	path := filepath.Join("artifacts", "context", hex.EncodeToString(h[:])+".json")
	if err = execution.Write(e.spec.Workspace, path, raw); err != nil {
		return "", err
	}
	ages := map[string]int{}
	versions := map[string]string{}
	for _, n := range nodes {
		body, _ := json.Marshal(n)
		sum := sha256.Sum256(body)
		version := hex.EncodeToString(sum[:])
		versions[n.ID] = version
		if e.state.ContextVersions[n.ID] == version {
			ages[n.ID] = e.state.ContextCold[n.ID]
		}
	}
	p := agentcontext.Project(nodes, ages)
	e.state.ContextVersions = versions
	e.state.ContextCold = p.Ages
	e.state.ContextPath = path
	if err = e.store.Commit(&e.state, "context.projected", map[string]any{"path": path, "sha256": hex.EncodeToString(h[:]), "hot": len(p.Hot), "cold": len(p.Cold)}); err != nil {
		return "", err
	}
	return p.Render(path), nil
}

func (e *engine) registerContextRead(add func(string, string, map[string]any, bool, bool, func(context.Context, contract.Call) (contract.ToolResult, error))) {
	add("context_read", "展开当前宿主任务关系快照中的原始节点；可用ids精确读取、query搜索、group筛选和分页。冷热折叠不删除任何原始证据。", tool.Object(map[string]any{"ids": map[string]any{"type": "array", "items": tool.String()}, "query": tool.String(), "group": tool.String(), "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50}}), true, true, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var in struct {
			IDs           []string
			Query, Group  string
			Offset, Limit int
		}
		if err := json.Unmarshal(c.Arguments, &in); err != nil {
			return contract.ToolResult{}, err
		}
		if e.state.ContextPath == "" {
			return jsonTool(map[string]any{"nodes": []any{}, "notice": "当前会话尚无宿主关系快照；可读取交接文件。"})
		}
		p, err := execution.Path(e.spec.Workspace, e.state.ContextPath)
		if err != nil {
			return contract.ToolResult{}, err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return contract.ToolResult{}, err
		}
		h := sha256.Sum256(raw)
		if filepath.Base(p) != hex.EncodeToString(h[:])+".json" {
			return contract.ToolResult{}, fmt.Errorf("关系快照完整性校验失败")
		}
		var nodes []agentcontext.RelationNode
		if err = json.Unmarshal(raw, &nodes); err != nil {
			return contract.ToolResult{}, err
		}
		result := []agentcontext.RelationNode{}
		for _, n := range nodes {
			if len(in.IDs) > 0 && !slices.Contains(in.IDs, n.ID) || in.Group != "" && in.Group != n.Group {
				continue
			}
			body, _ := json.Marshal(n)
			if in.Query != "" && !strings.Contains(strings.ToLower(string(body)), strings.ToLower(in.Query)) {
				continue
			}
			result = append(result, n)
		}
		if in.Limit <= 0 {
			in.Limit = 10
		}
		start := min(max(0, in.Offset), len(result))
		end := min(start+in.Limit, len(result))
		return jsonTool(map[string]any{"nodes": result[start:end], "total": len(result), "next_offset": end, "has_more": end < len(result)})
	})
}
