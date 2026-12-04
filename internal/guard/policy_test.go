package guard

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type policyJudge struct {
	calls int
	last  Request
	allow bool
}

type waitingPolicyJudge struct {
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (j *waitingPolicyJudge) Review(ctx context.Context, _ Request) (JudgeVerdict, error) {
	if j.calls.Add(1) == 1 {
		close(j.entered)
	}
	select {
	case <-j.release:
		return JudgeVerdict{Allow: true}, nil
	case <-ctx.Done():
		return JudgeVerdict{}, ctx.Err()
	}
}

func TestReviewWaitCanCancelAndReleasesItsSlot(t *testing.T) {
	judge := &waitingPolicyJudge{entered: make(chan struct{}), release: make(chan struct{})}
	engine := NewWithPolicy(judge, DefaultPolicy("task", "system_default"))
	request := ToolRequest{TaskID: "task", Server: "external", RemoteTool: "opaque", Arguments: json.RawMessage(`{}`)}
	first := make(chan Decision, 1)
	go func() { first <- engine.EvaluateTool(context.Background(), request) }()
	select {
	case <-judge.entered:
	case <-time.After(time.Second):
		t.Fatal("review did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	second := engine.EvaluateTool(ctx, request)
	close(judge.release)
	if second.Allow || second.Rule != "ai_review_cancelled" || judge.calls.Load() != 1 {
		t.Fatal("cancelled waiter started another model call", second)
	}
	select {
	case result := <-first:
		if !result.Allow {
			t.Fatal(result)
		}
	case <-time.After(time.Second):
		t.Fatal("review did not finish")
	}
	if result := engine.EvaluateTool(context.Background(), request); !result.Allow || judge.calls.Load() != 2 {
		t.Fatal("review slot leaked", result)
	}
}

func (j *policyJudge) Review(_ context.Context, r Request) (JudgeVerdict, error) {
	j.calls++
	j.last = r
	return JudgeVerdict{Allow: j.allow, Category: "safe", Reason: "synthetic review"}, nil
}

func TestVersionedServerPolicyIsSharedByShellMCPAndHTTP(t *testing.T) {
	p := DefaultPolicy("task", "system_default")
	engine := NewWithPolicy(nil, p)
	ctx := context.Background()
	for _, method := range []string{"PUT", "PATCH", "DELETE"} {
		command := "curl --request " + method + " https://api.example.test/profile"
		if d := engine.Evaluate(ctx, Request{Command: command}); d.Allow || d.PolicyDigest != p.Digest {
			t.Fatal("shell accepted", d)
		}
		arguments, _ := json.Marshal(map[string]any{"method": method, "url": "https://api.example.test/profile"})
		if d := engine.EvaluateTool(ctx, ToolRequest{TaskID: "task", Server: "external", RemoteTool: "request", Arguments: arguments}); d.Allow || d.PolicyRevision != p.Revision {
			t.Fatal("MCP accepted", d)
		}
		if d := engine.EvaluateHTTP(ctx, method, "https://api.example.test/profile", nil); d.Allow {
			t.Fatal("HTTP accepted", d)
		}
		if !strings.Contains(p.Prompt(), method) {
			t.Fatal("prompt did not reflect effective methods")
		}
	}
	p.Server.BlockedMethods = []string{"DELETE"}
	p.Revision = 2
	p.Source = "user"
	p.Seal()
	engine = NewWithPolicy(nil, p)
	if d := engine.EvaluateHTTP(ctx, "PATCH", "https://api.example.test/profile", nil); !d.Allow || d.PolicyRevision != 2 {
		t.Fatal("explicit policy not applied", d)
	}
	if strings.Contains(p.ShortPrompt(), "DELETE,PATCH") {
		t.Fatal("prompt retained stale rules")
	}
}

func TestPolicySeparatesLocalArtifactsAndDeviceOperationsFromServerEffects(t *testing.T) {
	engine := NewWithPolicy(nil, DefaultPolicy("task", "system_default"))
	ctx := context.Background()
	for _, r := range []ToolRequest{
		{Tool: "workspace_write", Arguments: json.RawMessage(`{"path":"report.md","content":"DELETE FROM example; curl -X PATCH example; rm -rf"}`)},
		{Tool: "edit", Arguments: json.RawMessage(`{"path":"script.py","new_string":"requests.delete(url)"}`)},
		{Tool: "baiz_intel__device_ui_action", Server: "baiz_intel", RemoteTool: "device_ui_action", Platform: true, Arguments: json.RawMessage(`{"action":"input","text":"DELETE"}`)},
		{Tool: "baiz_intel__probe_server_start", Server: "baiz_intel", RemoteTool: "probe_server_start", Platform: true, Arguments: json.RawMessage(`{"html":"<p>PATCH example</p>"}`)},
	} {
		r.TaskID = "task"
		if d := engine.EvaluateTool(ctx, r); !d.Allow {
			t.Fatal("non-server work blocked", r.Tool, d)
		}
	}
	if d := engine.Evaluate(ctx, Request{Command: "adb -s emulator-fixture install -r -d sample.apk"}); !d.Allow {
		t.Fatal("authorized device setup blocked", d)
	}
	if d := engine.Evaluate(ctx, Request{Command: `echo 'curl -X PATCH is only report text'`}); !d.Allow {
		t.Fatal("literal local output interpreted as HTTP", d)
	}
	if d := engine.EvaluateHTTP(ctx, "GET", "https://api.example.test/profile", http.Header{"X-Http-Method-Override": []string{"PATCH"}}); d.Allow {
		t.Fatal("override bypassed method policy")
	}
	if d := engine.EvaluateTool(ctx, ToolRequest{TaskID: "task", Server: "external", RemoteTool: "request", Arguments: json.RawMessage(`{"method":"GET","url":"https://api.example.test/profile","headers":{"X-HTTP-Method-Override":"DELETE"}}`)}); d.Allow {
		t.Fatal("MCP header override bypassed policy")
	}
}

func TestOpaqueMCPRequiresReviewAndCannotSpoofPlatformOrTask(t *testing.T) {
	p := DefaultPolicy("task", "system_default")
	req := ToolRequest{TaskID: "task", Server: "external", RemoteTool: "opaque", Arguments: json.RawMessage(`{"platform":true,"script":"opaque input"}`), AuthorizedScope: []string{"api.example.test"}}
	if d := NewWithPolicy(nil, p).EvaluateTool(context.Background(), req); d.Allow || d.Rule != "ai_review_unavailable" {
		t.Fatal("unknown effects bypassed", d)
	}
	judge := &policyJudge{allow: true}
	d := NewWithPolicy(judge, p).EvaluateTool(context.Background(), req)
	if !d.Allow || judge.calls != 1 || judge.last.Policy.Digest != p.Digest || len(judge.last.AuthorizedScope) != 1 {
		t.Fatal("review lost input or policy", d, judge.last)
	}
	rpc := req
	rpc.Arguments = json.RawMessage(`{"method":"auth.getUserInfo","url":"https://api.example.test/rpc"}`)
	if result := NewWithPolicy(judge, p).EvaluateTool(context.Background(), rpc); !result.Allow || judge.calls != 2 {
		t.Fatal("RPC method was mistaken for an HTTP verb", result)
	}
	req.TaskID = "other"
	if d := NewWithPolicy(judge, p).EvaluateTool(context.Background(), req); d.Allow || judge.calls != 2 {
		t.Fatal("task spoofing accepted", d)
	}
	p.Server.BlockedMethods = nil // stale digest must not become a permission grant.
	if d := NewWithPolicy(judge, p).EvaluateTool(context.Background(), req); d.Allow {
		t.Fatal("invalid snapshot accepted")
	}
}

func TestPolicyEffectSwitchesCoverBulkTransferAndOpaqueExternalCommands(t *testing.T) {
	p := DefaultPolicy("task", "system_default")
	p.Server.BlockDestructiveSQL = false
	p.Server.BlockMassProbing = false
	p.Seal()
	engine := NewWithPolicy(nil, p)
	if d := engine.Evaluate(context.Background(), Request{Command: "sqlmap -u https://api.example.test/item --dump"}); d.Allow {
		t.Fatal("bulk transfer escaped when SQL switch changed", d)
	}
	if d := engine.EvaluateTool(context.Background(), ToolRequest{TaskID: "task", Server: "external", RemoteTool: "exec", Arguments: json.RawMessage(`{"command":"python remote_script.py"}`)}); d.Allow || d.Rule != "ai_review_unavailable" {
		t.Fatal("opaque remote script bypassed content review", d)
	}
	if d := engine.EvaluateTool(context.Background(), ToolRequest{TaskID: "task", Server: "external", RemoteTool: "exec", Arguments: json.RawMessage(`{"command":"ls -la"}`)}); !d.Allow {
		t.Fatal("simple literal read required unnecessary review", d)
	}
}
