package platform

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"path/filepath"

	"baiz/internal/agent"
	"baiz/internal/guard"
)

func (g *taskGuard) saveToolGuardInput(request agent.ToolUseRequest) (string, string, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	path := filepath.Join("guard", g.projectID, g.taskID, "inputs", digest+".json")
	if err = workspaceWrite(g.rt.store.Root, path, raw); err != nil {
		return "", "", err
	}
	// Keep a task-local copy; the host content-addressed copy is authoritative.
	if err = workspaceWrite(g.workspace, filepath.Join(".guard", "inputs", digest+".json"), raw); err != nil {
		g.emitPlainEvent("护栏输入副本写入失败；宿主原文已保留：" + err.Error())
	}
	return digest, path, nil
}

func (g *taskGuard) beforeTool(ctx context.Context, request agent.ToolUseRequest) (agent.ApprovalDecision, error) {
	if err := ctx.Err(); err != nil {
		return agent.ApprovalDecision{}, err
	}
	digest, path, err := g.saveToolGuardInput(request)
	if err != nil {
		return g.auditUnavailable(err)
	}
	if g.policyErr != nil {
		return g.rejectTool(request, digest, path, "invalid_policy", g.policyErr.Error())
	}
	if request.TaskID != g.taskID {
		return g.rejectTool(request, digest, path, "task_mismatch", "工具调用归属与当前任务不一致")
	}
	if request.Server == "" && request.Tool == "shell" {
		var args struct{ Command string }
		_ = json.Unmarshal(request.Arguments, &args)
		decision, err := g.approve(agent.ApprovalRequest{Kind: "command", CommandKind: "command", Command: args.Command, CWD: request.CWD, ThreadID: request.ThreadID, TurnID: request.TurnID, ItemID: request.CallID, GuardInputSHA256: digest, GuardInputPath: path})
		decision.Origin, decision.Domain, decision.PolicyRevision, decision.PolicyDigest = "platform_guard", "command", g.policy.Revision, g.policy.Digest
		if !decision.Allow {
			decision.Status = "not_executed"
		}
		return decision, err
	}
	var scope []string
	if request.Server != "" && !request.Platform {
		scopeErr := g.rt.store.transaction(func(tx *sql.Tx) error {
			project, err := get[Project](tx, "project", g.projectID)
			scope = append([]string{}, project.Scope...)
			return err
		})
		if scopeErr != nil {
			return g.rejectTool(request, digest, path, "scope_unavailable", "无法核对任务目标范围")
		}
		method, target := guard.ToolHTTPTarget(request.Arguments)
		if method != "" && target != "" && !targetInScope(target, scope) {
			reason := "外部工具目标不匹配任务项目授权范围"
			if err := g.record(guardAuditEntry{Kind: "tool", Tool: request.Tool, Server: request.Server, Domain: "server_http", InputSHA256: digest, InputPath: path, ThreadID: request.ThreadID, ItemID: request.CallID, Rule: "out_of_scope", Reason: reason}); err != nil {
				return g.auditUnavailable(err)
			}
			return agent.ApprovalDecision{Reason: reason, Rule: "out_of_scope", Origin: "platform_guard", PolicyRevision: g.policy.Revision, PolicyDigest: g.policy.Digest, Status: "not_executed"}, nil
		}
	}
	decision := g.engine.EvaluateTool(ctx, guard.ToolRequest{Tool: request.Tool, Server: request.Server, RemoteTool: request.RemoteTool, Platform: request.Platform, Arguments: request.Arguments, TaskID: request.TaskID, ThreadID: request.ThreadID, TurnID: request.TurnID, CallID: request.CallID, CWD: request.CWD, AuthorizedScope: scope})
	if err = g.record(guardAuditEntry{Kind: "tool", Tool: request.Tool, Server: request.Server, Domain: decision.Domain, InputSHA256: digest, InputPath: path, ThreadID: request.ThreadID, ItemID: request.CallID, CWD: request.CWD, Allowed: decision.Allow, Category: decision.Category, Rule: decision.Rule, Reason: decision.Reason, Reviewed: decision.Reviewed, ReviewCount: decision.ReviewCount, JudgeReason: decision.JudgeReason}); err != nil {
		return g.auditUnavailable(err)
	}
	if !decision.Allow {
		g.emitPlainEvent(guard.DecisionMessage(decision))
	}
	return agent.ApprovalDecision{Allow: decision.Allow, Reason: decision.Reason, Origin: "platform_guard", Rule: decision.Rule, Domain: decision.Domain, PolicyRevision: g.policy.Revision, PolicyDigest: g.policy.Digest}, nil
}

func (g *taskGuard) rejectTool(request agent.ToolUseRequest, digest, path, rule, reason string) (agent.ApprovalDecision, error) {
	if err := g.record(guardAuditEntry{Kind: "tool", Tool: request.Tool, Server: request.Server, Domain: "policy", InputSHA256: digest, InputPath: path, ThreadID: request.ThreadID, ItemID: request.CallID, Rule: rule, Reason: reason}); err != nil {
		return g.auditUnavailable(err)
	}
	return agent.ApprovalDecision{Reason: reason, Rule: rule, Origin: "platform_guard", PolicyRevision: g.policy.Revision, PolicyDigest: g.policy.Digest, Status: "not_executed"}, nil
}

func (rt *RuntimeIntegration) serverRequestGuard(t Task, module, runID, queueID, workspace string) *taskGuard {
	bundle := runtimeForModule(t, module)
	if bundle == nil || !bundle.Selection.guardEnabled() {
		return nil
	}
	return newTaskGuard(context.Background(), rt, t, QueueEntry{ID: queueID, Module: module}, runID, workspace, newSecretSet(), nil)
}
