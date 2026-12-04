package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
)

// Discovery changes prompt size, never the tool execution permission or catalog.
func (e *engine) registerDiscovery(add func(string, string, map[string]any, bool, bool, func(context.Context, contract.Call) (contract.ToolResult, error))) {
	add("tool_search", "搜索完整工具目录并加载匹配工具的参数定义；下一次请求可直接调用。主/子Agent权限相同。query可用工具名、服务器名或描述关键词；names精确加载；空query分页列出全部。MCP/设备/流量/探针/情报等扩展工具均从此检索，未加载不表示无权限。", tool.Object(map[string]any{
		"query": tool.String(), "names": map[string]any{"type": "array", "items": tool.String()},
		"offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
	}), true, true, func(ctx context.Context, c contract.Call) (contract.ToolResult, error) {
		var in struct {
			Query         string
			Names         []string
			Offset, Limit int
		}
		if err := json.Unmarshal(c.Arguments, &in); err != nil {
			return contract.ToolResult{}, err
		}
		if in.Limit <= 0 {
			in.Limit = 10
		}
		if in.Offset < 0 || len(in.Names) > 50 {
			return contract.ToolResult{}, fmt.Errorf("工具检索参数超出分页范围")
		}
		for _, name := range in.Names {
			if _, ok := e.tools[name]; !ok {
				return contract.ToolResult{}, fmt.Errorf("工具未在当前目录注册：%s", name)
			}
		}
		matches := []contract.Tool{}
		words := strings.Fields(strings.ToLower(in.Query))
		for _, def := range e.allDefinitions() {
			if len(in.Names) > 0 && !slices.Contains(in.Names, def.Name) {
				continue
			}
			haystack := strings.ToLower(def.Name + " " + def.Description)
			match := true
			for _, word := range words {
				if !strings.Contains(haystack, word) {
					match = false
					break
				}
			}
			if match {
				matches = append(matches, def)
			}
		}
		start := min(in.Offset, len(matches))
		end := min(start+in.Limit, len(matches))
		for _, def := range matches[start:end] {
			if !slices.Contains(e.state.LoadedTools, def.Name) {
				e.state.LoadedTools = append(e.state.LoadedTools, def.Name)
			}
		}
		slices.Sort(e.state.LoadedTools)
		return jsonTool(map[string]any{"tools": matches[start:end], "total": len(matches), "next_offset": end, "has_more": end < len(matches), "notice": "已返回的定义已加载；所有已注册工具都可检索使用，职责不删减权限。"})
	})
}
