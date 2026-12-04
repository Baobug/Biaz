package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
	"baiz/internal/mcp"
)

func TestMCPAliasesExposeAllPagesAndCallOriginalNames(t *testing.T) {
	names := []string{"auth.getUserInfo"}
	for i := 1; i < 23; i++ {
		names = append(names, strings.Repeat("long_operation_", 6)+strconv.Itoa(i))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any
			Method string
			Params json.RawMessage
		}
		json.NewDecoder(r.Body).Decode(&req)
		result := any(map[string]any{})
		switch req.Method {
		case "tools/list":
			var args struct{ Cursor string }
			json.Unmarshal(req.Params, &args)
			page, _ := strconv.Atoi(args.Cursor)
			value := map[string]any{"tools": []any{map[string]any{"name": names[page], "inputSchema": tool.Object(map[string]any{})}}}
			if page+1 < len(names) {
				value["nextCursor"] = strconv.Itoa(page + 1)
			}
			result = value
		case "tools/call":
			var args struct{ Name string }
			json.Unmarshal(req.Params, &args)
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": args.Name}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()
	client := mcp.HTTP(server.URL, "")
	defer client.Close()
	e := &engine{}
	tools, err := e.loadMCPTools(context.Background(), MCPServer{ID: strings.Repeat("s", 63), Transport: "http"}, client)
	if err != nil || len(tools) != len(names) {
		t.Fatal("MCP directory was truncated", len(tools), err)
	}
	aliases := map[string]bool{}
	for i, tool := range tools {
		if len(tool.definition.Name) > 64 || !identifier.MatchString(tool.definition.Name) || aliases[tool.definition.Name] {
			t.Fatal("invalid/colliding alias", tool.definition.Name)
		}
		aliases[tool.definition.Name] = true
		result, err := tool.run(context.Background(), contract.Call{ID: fmt.Sprint(i), Arguments: json.RawMessage(`{}`)})
		if err != nil || result.Text != names[i] {
			t.Fatal("alias did not call original tool", i, result.Text, err)
		}
	}
	if mcpToolAlias("fixture", "echo") != "fixture__echo" {
		t.Fatal("ordinary names changed")
	}
}
func TestMCPCursorCyclesFailExplicitly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any
			Params struct{ Cursor string }
		}
		json.NewDecoder(r.Body).Decode(&req)
		next := "a"
		if req.Params.Cursor == "a" {
			next = "b"
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": []any{}, "nextCursor": next}})
	}))
	defer server.Close()
	client := mcp.HTTP(server.URL, "")
	defer client.Close()
	if _, err := (&engine{}).loadMCPTools(context.Background(), MCPServer{ID: "cycle"}, client); err == nil {
		t.Fatal("cyclic directory silently accepted")
	}
}
