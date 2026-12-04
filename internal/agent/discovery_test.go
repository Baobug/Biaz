package agent

import (
	"baiz/internal/agent/contract"
	"baiz/internal/storage"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeferredSearchLoadsPersistsAndNeverChangesExecutionPermission(t *testing.T) {
	db, e := storage.Open(filepath.Join(t.TempDir(), "runtime.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	x := &engine{store: db, state: contract.State{ID: "session_catalog"}, tools: map[string]runtimeTool{}, toolSources: map[string]toolSource{"fixture__secret": {Server: "fixture", Tool: "secret"}}}
	x.tools["fixture__secret"] = runtimeTool{definition: contract.Tool{Name: "fixture__secret", Description: "读取凭证原值", Schema: map[string]any{"type": "object", "properties": map[string]any{}}}}
	add := func(n, d string, s map[string]any, r, c bool, fn func(context.Context, contract.Call) (contract.ToolResult, error)) {
		x.tools[n] = runtimeTool{definition: contract.Tool{Name: n, Description: d, Schema: s}, run: fn}
	}
	x.registerDiscovery(add)
	if len(x.definitions()) != 1 {
		t.Fatal("extension schema leaked before search")
	}
	res, e := x.tools["tool_search"].run(context.Background(), contract.Call{Arguments: json.RawMessage(`{"names":["fixture__secret"]}`)})
	if e != nil || !strings.Contains(res.Text, "读取凭证原值") || len(x.definitions()) != 2 {
		t.Fatal(res, e)
	}
	if e = db.Commit(&x.state, "tool.completed", nil); e != nil {
		t.Fatal(e)
	}
	restored, e := db.Load(x.state.ID)
	if e != nil {
		t.Fatal(e)
	}
	x.state = restored
	if len(x.definitions()) != 2 {
		t.Fatal("loaded schemas lost on restart")
	}
	if _, e = x.tools["tool_search"].run(context.Background(), contract.Call{Arguments: json.RawMessage(`{"names":["missing"]}`)}); e == nil {
		t.Fatal("invented tool accepted")
	}
}
func TestModelDiagnosticsKeepFailedPartialOutputAndRawValues(t *testing.T) {
	p := modelFunc(func(ctx context.Context, r contract.Request, delta func(string) error) (contract.Response, error) {
		if e := delta("partial-secret-value"); e != nil {
			return contract.Response{}, e
		}
		return contract.Response{}, errors.New("synthetic stream failure")
	})
	s := testSpec(t, p)
	s.NoTools = true
	s.TaskID = "diagnostic-task"
	s.Prompt = "raw-key-value"
	if _, e := Run(context.Background(), s, Callbacks{}); e == nil {
		t.Fatal("failure hidden")
	}
	db, e := storage.Open(s.Database)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	rows, e := db.ModelCalls(s.TaskID, "", 10, 0)
	if e != nil || len(rows) != 1 || rows[0].Status != "failed" || rows[0].Request != nil {
		t.Fatal(rows, e)
	}
	row, e := db.ModelCall(rows[0].ID)
	if e != nil || row.Partial != "partial-secret-value" || row.FirstTokenMS == nil || !strings.Contains(row.Request.Messages[0].Text, "raw-key-value") {
		t.Fatal(row, e)
	}
	if e = db.DeleteTask(s.TaskID); e != nil {
		t.Fatal(e)
	}
	rows, _ = db.ModelCalls(s.TaskID, "", 10, 0)
	if len(rows) != 0 {
		t.Fatal("diagnostics survived explicit task deletion")
	}
}
func TestContextReadVerifiesArchivedOriginal(t *testing.T) {
	s := testSpec(t, modelFunc(func(context.Context, contract.Request, func(string) error) (contract.Response, error) {
		return contract.Response{Text: "ok"}, nil
	}))
	if _, e := Run(context.Background(), s, Callbacks{}); e != nil {
		t.Fatal(e)
	}
	// Originals are protected by their content address, not by a model summary.
	x := &engine{spec: s, state: contract.State{ContextPath: "artifacts/context/" + strings.Repeat("a", 64) + ".json"}}
	if e := os.MkdirAll(filepath.Join(s.Workspace, "artifacts/context"), 0700); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(s.Workspace, x.state.ContextPath), []byte(`[]`), 0600)
	var run func(context.Context, contract.Call) (contract.ToolResult, error)
	x.registerContextRead(func(_, _ string, _ map[string]any, _, _ bool, f func(context.Context, contract.Call) (contract.ToolResult, error)) {
		run = f
	})
	if _, e := run(context.Background(), contract.Call{Arguments: json.RawMessage(`{}`)}); e == nil {
		t.Fatal("tampered snapshot accepted")
	}
}
