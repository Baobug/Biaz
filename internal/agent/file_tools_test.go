package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent/contract"
	"baiz/internal/agent/tool"
)

func fileToolFixture(t *testing.T) (*engine, func(string, any) (contract.ToolResult, error)) {
	t.Helper()
	e := &engine{spec: Spec{Workspace: t.TempDir()}, tools: map[string]runtimeTool{}}
	e.registerFileTools(func(name, description string, schema map[string]any, read, control bool, fn func(context.Context, contract.Call) (contract.ToolResult, error)) {
		e.tools[name] = runtimeTool{definition: contract.Tool{Name: name, Schema: schema}, run: fn}
	})
	return e, func(name string, args any) (contract.ToolResult, error) {
		raw, _ := json.Marshal(args)
		entry := e.tools[name]
		if err := tool.Validate(entry.definition.Schema, raw); err != nil {
			return contract.ToolResult{}, err
		}
		return entry.run(context.Background(), contract.Call{ID: "fixture", Arguments: raw})
	}
}

func TestPagedReadAndExactEditsPreserveOriginalValuesAndCRLF(t *testing.T) {
	e, call := fileToolFixture(t)
	path := filepath.Join(e.spec.Workspace, "source.txt")
	original := "line-one\r\n凭证=synthetic-secret-原值\r\nline-three\r\n"
	os.WriteFile(path, []byte(original), 0600)
	result, err := call("read", map[string]any{"path": "source.txt", "offset": 2, "limit": 1})
	if err != nil || !strings.Contains(result.Text, "凭证=synthetic-secret-原值\r\n") || strings.Contains(result.Text, "line-three") {
		t.Fatal(result, err)
	}
	if _, err = call("edit", map[string]any{"path": "source.txt", "old_string": "凭证=synthetic-secret-原值\n", "new_string": "凭证=updated-原值\n", "expected_sha256": fileDigest([]byte(original))}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != "line-one\r\n凭证=updated-原值\r\nline-three\r\n" {
		t.Fatal("newline or original text changed", string(raw))
	}
	if _, err = call("write", map[string]any{"path": "source.txt", "content": "stale overwrite", "expected_sha256": fileDigest([]byte(original))}); err == nil {
		t.Fatal("stale write overwrote another agent")
	}
	if _, err = call("write", map[string]any{"path": "source.txt", "content": "wrong", "expected_sha256": "missing"}); err == nil {
		t.Fatal("create-only overwrote existing file")
	}
}

func TestFileToolsRejectAmbiguousEditsAndUnsafePaths(t *testing.T) {
	e, call := fileToolFixture(t)
	os.WriteFile(filepath.Join(e.spec.Workspace, "code.go"), []byte("same\nsame\n"), 0600)
	if _, err := call("edit", map[string]any{"path": "code.go", "old_string": "same", "new_string": "new"}); err == nil {
		t.Fatal("ambiguous edit succeeded")
	}
	if _, err := call("edit", map[string]any{"path": "code.go", "old_string": "same", "new_string": "new", "replace_all": true}); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	os.Symlink(outside, filepath.Join(e.spec.Workspace, "escape"))
	for _, path := range []string{"../outside", "escape/new.txt", ".baiz-agent/internal", ".git/config"} {
		if _, err := call("write", map[string]any{"path": path, "content": "denied"}); err == nil {
			t.Fatal("unsafe write", path)
		}
	}
}

func TestPatchValidatesEveryFileBeforeMutationAndPreservesLineDeletion(t *testing.T) {
	e, call := fileToolFixture(t)
	path := filepath.Join(e.spec.Workspace, "one.txt")
	os.WriteFile(path, []byte("first\nremove\nlast\n"), 0600)
	patch := "*** Begin Patch\n*** Update File: one.txt\n@@\n first\n-remove\n last\n*** Add File: nested/new.txt\n+new original secret\n*** End Patch"
	if _, err := call("apply_patch", map[string]any{"patch": patch}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != "first\nlast\n" {
		t.Fatal("deleted line left spurious blank line", string(raw))
	}
	bad := "*** Begin Patch\n*** Update File: one.txt\n@@\n-first\n+changed\n*** Update File: missing.txt\n@@\n-not-there\n+new\n*** End Patch"
	if _, err := call("apply_patch", map[string]any{"patch": bad}); err == nil {
		t.Fatal("invalid multi-file patch succeeded")
	}
	raw, _ = os.ReadFile(path)
	if string(raw) != "first\nlast\n" {
		t.Fatal("verification failure partially wrote files")
	}
}

func TestGlobAndGrepExposeSecretsAndPaginateWithinChosenDirectory(t *testing.T) {
	e, call := fileToolFixture(t)
	os.MkdirAll(filepath.Join(e.spec.Workspace, "src", "nested"), 0700)
	for _, name := range []string{"a.go", "nested/b.go", "nested/c.go"} {
		os.WriteFile(filepath.Join(e.spec.Workspace, "src", name), []byte("credential=synthetic-original\nother\n"), 0600)
	}
	result, err := call("glob", map[string]any{"path": "src", "pattern": "**/*.go", "limit": 2})
	if err != nil || !strings.Contains(result.Text, `"has_more":true`) {
		t.Fatal(result, err)
	}
	result, err = call("grep", map[string]any{"path": "src", "glob": "**/*.go", "pattern": "credential=", "literal": true, "limit": 2})
	if err != nil || !strings.Contains(result.Text, "synthetic-original") || !strings.Contains(result.Text, `"line":1`) || !strings.Contains(result.Text, `"has_more":true`) {
		t.Fatal(result, err)
	}
}

func TestGrepFallbackSearchesNestedFileNamesWithoutNativeRG(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	e, call := fileToolFixture(t)
	os.MkdirAll(filepath.Join(e.spec.Workspace, "src", "nested"), 0700)
	os.WriteFile(filepath.Join(e.spec.Workspace, "src", "nested", "sample.go"), []byte("original-match\n"), 0600)
	result, err := call("grep", map[string]any{"path": "src", "glob": "*.go", "pattern": "original-match"})
	if err != nil || !strings.Contains(result.Text, "sample.go") {
		t.Fatal(result, err)
	}
}
