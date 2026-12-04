package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"baiz/internal/agent/contract"
	"baiz/internal/mcp"
)

type toolSource struct {
	Server   string `json:"server"`
	Tool     string `json:"tool"`
	Platform bool   `json:"platform,omitempty"`
}

type mcpCatalog struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Tools  int    `json:"tools"`
	Reason string `json:"reason,omitempty"`
}

// Preserve ordinary names and map longer/non-provider-compatible names to a
// stable alias. The RPC always uses the original server tool name.
func mcpToolAlias(server, remote string) string {
	name := server + "__" + remote
	if len(name) <= 64 && identifier.MatchString(name) {
		return name
	}
	sum := sha256.Sum256([]byte(server + "\x00" + remote))
	var prefix strings.Builder
	for _, r := range name {
		if prefix.Len() >= 47 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			prefix.WriteRune(r)
		} else {
			prefix.WriteByte('_')
		}
	}
	return prefix.String() + "_" + hex.EncodeToString(sum[:8])
}

func (e *engine) loadMCPTools(ctx context.Context, server MCPServer, client *mcp.Client) ([]runtimeTool, error) {
	result := []runtimeTool{}
	cursor := ""
	seen := map[string]bool{"": true}
	names := map[string]bool{}
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		callctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		raw, err := client.Call(callctx, "tools/list", params)
		cancel()
		if err != nil {
			return nil, err
		}
		e.touch()
		var list struct {
			Tools []struct {
				Name, Description string
				Schema            map[string]any `json:"inputSchema"`
				Annotations       struct {
					ReadOnly bool `json:"readOnlyHint"`
				} `json:"annotations"`
			}
			Next string `json:"nextCursor"`
		}
		if err = json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		for _, t := range list.Tools {
			remote := t.Name
			if remote == "" || names[remote] || t.Schema == nil {
				return nil, fmt.Errorf("invalid or duplicate MCP tool definition")
			}
			names[remote] = true
			def := contract.Tool{Name: mcpToolAlias(server.ID, remote), Description: "MCP " + server.ID + " / " + remote + "\n" + t.Description, Schema: t.Schema, ReadOnly: t.Annotations.ReadOnly && server.Transport == "inprocess", ConcurrentSafe: false}
			if e.toolSources == nil {
				e.toolSources = map[string]toolSource{}
			}
			e.toolSources[def.Name] = toolSource{Server: server.ID, Tool: remote, Platform: server.Transport == "inprocess"}
			result = append(result, runtimeTool{definition: def, run: func(callctx context.Context, c contract.Call) (contract.ToolResult, error) {
				raw, err := client.Call(callctx, "tools/call", map[string]any{"name": remote, "arguments": c.Arguments})
				if err != nil {
					return contract.ToolResult{}, err
				}
				var response struct {
					Content []map[string]any
					IsError bool
				}
				if err = json.Unmarshal(raw, &response); err != nil {
					return contract.ToolResult{}, err
				}
				var text strings.Builder
				parts := []any{}
				for _, p := range response.Content {
					switch p["type"] {
					case "text":
						v, _ := p["text"].(string)
						text.WriteString(v)
						parts = append(parts, map[string]any{"type": "input_text", "text": v})
					case "image":
						data, _ := p["data"].(string)
						mime, _ := p["mimeType"].(string)
						parts = append(parts, map[string]any{"type": "input_image", "image_url": "data:" + mime + ";base64," + data})
					}
				}
				return contract.ToolResult{Text: text.String(), Content: parts, Error: response.IsError}, nil
			}})
		}
		if list.Next == "" {
			return result, nil
		}
		if seen[list.Next] {
			return nil, fmt.Errorf("MCP cursor repeated")
		}
		seen[list.Next] = true
		cursor = list.Next
	}
}

func (e *engine) recordToolCatalog(servers []mcpCatalog) error {
	definitions := e.allDefinitions()
	names := make([]string, 0, len(definitions))
	sources := map[string]toolSource{}
	for _, t := range definitions {
		names = append(names, t.Name)
		if source, ok := e.toolSources[t.Name]; ok {
			sources[t.Name] = source
		}
	}
	for _, server := range servers {
		if server.Status != "ready" {
			e.state.Messages = append(e.state.Messages, contract.Message{Role: "user", Text: "宿主工具目录：MCP " + server.ID + " 暂不可用（" + server.Reason + "）。其他已载入工具仍可使用；不要将未连接描述为主/子 Agent 权限不同。"})
		}
	}
	return e.store.Commit(&e.state, "tools.ready", map[string]any{"role_id": e.spec.RoleID, "depth": e.spec.Depth, "no_tools": e.spec.NoTools, "tools": names, "servers": servers, "tool_sources": sources})
}
