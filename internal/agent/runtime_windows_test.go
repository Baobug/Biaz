package agent

import (
	"baiz/internal/agent/contract"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsAgentShellAndPersistentResume(t *testing.T) {
	step := 0
	model := modelFunc(func(ctx context.Context, r contract.Request, delta func(string) error) (contract.Response, error) {
		step++
		if step == 1 {
			return contract.Response{Calls: []contract.Call{{ID: "windows-shell", Name: "shell", Arguments: json.RawMessage(`{"command":"Write-Output '中文 agent fixture'"}`)}}}, nil
		}
		if step == 2 {
			if last := r.Messages[len(r.Messages)-1]; last.Role != "tool" || !strings.Contains(last.Text, "中文 agent fixture") {
				t.Fatal("native Windows tool result missing", last)
			}
			return contract.Response{Text: "verified"}, nil
		}
		if len(r.Messages) < 5 {
			t.Fatal("session history not restored")
		}
		return contract.Response{Text: "resumed"}, nil
	})
	root := filepath.Join(t.TempDir(), "资料 空格 & 百分比%#")
	if e := os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	spec := testSpec(t, model)
	spec.Workspace = root
	spec.Home = filepath.Join(root, ".baiz-agent")
	spec.Database = filepath.Join(root, "agent.sqlite")
	spec.Env = os.Environ()
	callbacks := Callbacks{Approve: func(request ApprovalRequest) (ApprovalDecision, error) {
		if !strings.Contains(request.Command, "中文 agent fixture") {
			t.Fatal("unexpected synthetic command", request.Command)
		}
		return ApprovalDecision{Allow: true}, nil
	}}
	out, e := Run(context.Background(), spec, callbacks)
	if e != nil || out != "verified" {
		t.Fatal(out, e)
	}
	spec.Prompt = "follow up"
	out, e = Run(context.Background(), spec, callbacks)
	if e != nil || out != "resumed" {
		t.Fatal(out, e)
	}
}
