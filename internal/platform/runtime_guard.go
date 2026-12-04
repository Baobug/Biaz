package platform

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"baiz/internal/agent"
	"baiz/internal/guard"
)

type guardAuditEntry struct {
	Origin           string             `json:"origin,omitempty"`
	Domain           string             `json:"domain,omitempty"`
	PolicyRevision   int                `json:"policy_revision,omitempty"`
	PolicyDigest     string             `json:"policy_digest,omitempty"`
	Tool             string             `json:"tool,omitempty"`
	Server           string             `json:"server,omitempty"`
	InputSHA256      string             `json:"input_sha256,omitempty"`
	InputPath        string             `json:"input_path,omitempty"`
	ExecutionStatus  string             `json:"execution_status,omitempty"`
	Time             string             `json:"time"`
	RunID            string             `json:"run_id"`
	Module           string             `json:"module"`
	Kind             string             `json:"kind"`
	Command          string             `json:"command,omitempty"`
	CWD              string             `json:"cwd,omitempty"`
	ThreadID         string             `json:"thread_id,omitempty"`
	ItemID           string             `json:"item_id,omitempty"`
	Allowed          bool               `json:"allowed"`
	Category         string             `json:"category,omitempty"`
	Rule             string             `json:"rule,omitempty"`
	Reason           string             `json:"reason,omitempty"`
	Reviewed         bool               `json:"reviewed,omitempty"`
	JudgeReason      string             `json:"judge_reason,omitempty"`
	CommandSHA256    string             `json:"command_sha256,omitempty"`
	CommandBytes     int                `json:"command_bytes,omitempty"`
	CommandTruncated bool               `json:"command_truncated,omitempty"`
	ReviewCount      int                `json:"review_count,omitempty"`
	Scripts          []guardScriptAudit `json:"scripts,omitempty"`
	CommandReview    *guard.Decision    `json:"command_review,omitempty"`
}

type guardScriptAudit struct {
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	Bytes       int    `json:"bytes"`
	Allowed     bool   `json:"allowed"`
	Reviewed    bool   `json:"reviewed"`
	Rule        string `json:"rule"`
	Reason      string `json:"reason,omitempty"`
	JudgeReason string `json:"judge_reason,omitempty"`
}

type taskGuard struct {
	policy     guard.PolicySnapshot
	policyErr  error
	ctx        context.Context
	rt         *RuntimeIntegration
	engine     *guard.Engine
	projectID  string
	taskID     string
	queueID    string
	runID      string
	module     string
	workspace  string
	secrets    *secretSet
	mu         sync.Mutex
	total      int
	blocked    int
	reviewed   int
	categories map[string]int
}

func newTaskGuard(ctx context.Context, rt *RuntimeIntegration, t Task, q QueueEntry, runID, workspace string, secrets *secretSet, judge guard.Judge) *taskGuard {
	policy := effectiveGuardPolicy(t)
	return &taskGuard{policy: policy, policyErr: policy.Validate(t.ID), ctx: ctx, rt: rt, engine: guard.NewWithPolicy(judge, policy), projectID: t.ProjectID, taskID: t.ID, queueID: q.ID, runID: runID, module: q.Module, workspace: workspace, secrets: secrets, categories: map[string]int{}}
}

// approve answers a BaizAgent approval request. Commands go through the guard
// engine; every other escalation is denied because the task already runs with
// workspace-write and an explicit network choice.
func (g *taskGuard) approve(req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
	switch req.Kind {
	case "command", "legacy_command":
		var decision guard.Decision
		if reason := req.CommandRefusal(); reason != "" {
			decision = guard.Decision{Category: "permissions", Rule: "deny_incomplete_or_escalated_command", Reason: reason}
		} else {
			decision = g.engine.Evaluate(g.ctx, guard.Request{Command: req.Command, CWD: req.CWD, Module: g.module, ThreadID: req.ThreadID, TurnID: req.TurnID})
		}
		var scripts []guardScriptAudit
		var commandReview *guard.Decision
		if decision.Reviewed {
			copy := decision
			commandReview = &copy
		}
		if decision.Allow && decision.Rule != "read_only" {
			var scriptDecision *guard.Decision
			scripts, scriptDecision = g.inspectScripts(req.Command, req.CWD)
			for _, script := range scripts {
				if script.Reviewed {
					decision.ReviewCount++
					decision.Reviewed = true
					decision.JudgeReason = script.JudgeReason
				}
			}
			if scriptDecision != nil {
				count := decision.ReviewCount
				decision = *scriptDecision
				decision.ReviewCount = count
				decision.Reviewed = count > 0
			} else if decision.Reviewed && decision.Category == "" {
				decision.Category, decision.Rule, decision.Reason = "script_review", "script_ai_allow", "已检查所识别脚本并保留 AI 复核放行依据"
			}
		}
		if err := g.record(guardAuditEntry{Kind: req.Kind, Tool: "shell", Domain: "command", InputSHA256: req.GuardInputSHA256, InputPath: req.GuardInputPath, Command: req.Command, CommandSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(req.Command))), CommandBytes: len(req.Command), Scripts: scripts, CommandReview: commandReview, ReviewCount: decision.ReviewCount, CWD: req.CWD, ThreadID: req.ThreadID, ItemID: req.ItemID, Allowed: decision.Allow, Category: decision.Category, Rule: decision.Rule, Reason: decision.Reason, Reviewed: decision.Reviewed, JudgeReason: decision.JudgeReason}); err != nil {
			return g.auditUnavailable(err)
		}
		if !decision.Allow || decision.Reviewed {
			g.emitEvent(decision, req)
		}
		reason := decision.Reason
		if reason == "" {
			reason = "护栏允许"
		}
		return agent.ApprovalDecision{Allow: decision.Allow, Reason: reason}, nil
	case "file_change", "legacy_patch":
		reason := "当前策略拒绝需升级审批的文件修改；请仅在任务工作区内保存产物。"
		if err := g.record(guardAuditEntry{Kind: req.Kind, Command: req.Command, ItemID: req.ItemID, Category: "file_change", Rule: "deny_outside_workspace", Reason: reason}); err != nil {
			return g.auditUnavailable(err)
		}
		g.emitPlainEvent("护栏拒绝文件修改：" + reason)
		return agent.ApprovalDecision{Allow: false, Reason: reason}, nil
	case "permissions":
		reason := "不允许提升沙箱或网络权限；请在工作区内使用只读最小证明。"
		if err := g.record(guardAuditEntry{Kind: req.Kind, CWD: req.CWD, ItemID: req.ItemID, Category: "permissions", Rule: "deny_escalation", Reason: reason}); err != nil {
			return g.auditUnavailable(err)
		}
		g.emitPlainEvent("护栏拒绝权限提升：" + reason)
		return agent.ApprovalDecision{Allow: false, Reason: reason}, nil
	default:
		reason := "未知审批类型，按保护策略拒绝。"
		if err := g.record(guardAuditEntry{Kind: req.Kind, Category: "unknown", Rule: "deny_unknown", Reason: reason}); err != nil {
			return g.auditUnavailable(err)
		}
		return agent.ApprovalDecision{Allow: false, Reason: reason}, nil
	}
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return env[i][len(prefix):]
		}
	}
	return ""
}

func (g *taskGuard) record(entry guardAuditEntry) error {
	entry.Origin, entry.PolicyRevision, entry.PolicyDigest = "platform_guard", g.policy.Revision, g.policy.Digest
	if entry.ExecutionStatus == "" {
		entry.ExecutionStatus = "approved"
		if !entry.Allowed {
			entry.ExecutionStatus = "not_executed"
		}
	}
	entry.Time = now()
	entry.RunID = g.runID
	entry.Module = g.module
	entry.CommandTruncated = len(entry.Command) > 2000
	entry.Command = truncateText(entry.Command, 2000)
	entry.Reason = truncateText(entry.Reason, 1000)
	entry.JudgeReason = truncateText(entry.JudgeReason, 500)
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	host := filepath.Join(g.rt.store.Root, "guard", g.projectID, g.taskID, g.queueID+".jsonl")
	if err := appendGuardLine(host, raw); err != nil {
		return err
	}
	// The host log is authoritative. A damaged workspace copy cannot silently
	// suppress it or make the already-recorded decision disagree with execution.
	dir, copyErr := workspaceDir(g.workspace, ".guard")
	if copyErr == nil {
		copyErr = appendGuardLine(filepath.Join(dir, "audit.jsonl"), raw)
	}
	if copyErr != nil {
		g.emitPlainEvent("护栏工作区审计副本写入失败；宿主记录已保存：" + copyErr.Error())
	}
	g.mu.Lock()
	g.total++
	if !entry.Allowed {
		g.blocked++
	}
	if entry.Reviewed {
		g.reviewed += max(1, entry.ReviewCount)
	}
	if entry.Category != "" {
		g.categories[entry.Category]++
	}
	g.mu.Unlock()
	return nil
}

func (g *taskGuard) auditUnavailable(err error) (agent.ApprovalDecision, error) {
	reason := "护栏宿主审计写入失败，已拒绝本次审批：" + err.Error()
	g.emitPlainEvent(reason)
	return agent.ApprovalDecision{Allow: false, Reason: reason}, nil
}

func (g *taskGuard) emitEvent(decision guard.Decision, req agent.ApprovalRequest) {
	label := "护栏复核后拦截"
	if decision.Allow {
		label = "护栏 AI 复核后放行"
	}
	text := fmt.Sprintf("%s（%s/%s）：%s", label, decision.Category, decision.Rule, decision.Reason)
	if decision.JudgeReason != "" && decision.JudgeReason != decision.Reason {
		text += "；复核意见：" + decision.JudgeReason
	}
	if req.Command != "" {
		text += "。命令：" + req.Command
	}
	g.emitPlainEvent(text)
}

func (g *taskGuard) emitPlainEvent(text string) {
	text = truncateText(text, 1000)
	_ = g.rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", g.taskID)
		if err != nil {
			return err
		}
		entry, err := get[QueueEntry](tx, moduleQueueKind, g.queueID)
		if err != nil || entry.Status != "running" {
			return nil
		}
		event(&current, "guard", text)
		if len(current.Events) > 400 {
			current.Events = current.Events[len(current.Events)-400:]
		}
		return save(tx, "task", current.ID, current)
	})
}

func (g *taskGuard) summaryLine() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.total == 0 {
		return ""
	}
	line := fmt.Sprintf("护栏审计：审批请求 %d 次，拦截 %d 次，AI 复核 %d 次。", g.total, g.blocked, g.reviewed)
	if len(g.categories) > 0 {
		keys := make([]string, 0, len(g.categories))
		for key := range g.categories {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, fmt.Sprintf("%s×%d", key, g.categories[key]))
		}
		line += " 类别：" + strings.Join(parts, "、") + "。"
	}
	return line
}

var (
	scriptInvocation = regexp.MustCompile(`(?:^|[\s;&|()'"])(?:bash|zsh|sh|dash|python|python3|node|php|ruby|perl|source|\.)\s+(?:-[^\s;&|'"]+\s+)*([^\s;&|'"()]+\.(?:sh|bash|zsh|py|js|mjs|cjs|php|rb|pl))(?:\s|$|[;&|)])`)
	directScript     = regexp.MustCompile(`(?:^|[\s;&|()'"])(\.{0,2}/[^\s;&|'"()]+\.(?:sh|bash|zsh|py|js|mjs|cjs|php|rb|pl))(?:\s|$|[;&|)])`)
	sqlScript        = regexp.MustCompile(`\b(?:mysql|mariadb|psql|sqlite3|sqlcmd)\b[^\n;&|]*(?:<\s*|(?:-f|--file|\.read)\s+)([^\s;&|'"()]+\.sql)(?:\s|$|[;&|)])`)
)

func scriptPaths(command string) []string {
	paths := []string{}
	seen := map[string]bool{}
	for _, re := range []*regexp.Regexp{scriptInvocation, directScript, sqlScript} {
		for _, match := range re.FindAllStringSubmatch(command, -1) {
			path := match[1]
			if !seen[path] {
				seen[path] = true
				paths = append(paths, path)
			}
		}
	}
	return paths
}

const maxGuardScriptDepth = 4

// Limits mean incomplete inspection, so any still-unread nested invocation
// blocks approval. Every inspected file retains its hash and review decision.
func (g *taskGuard) inspectScripts(command, cwd string) ([]guardScriptAudit, *guard.Decision) {
	type pending struct {
		path, dir string
		depth     int
	}
	queue := []pending{}
	for _, path := range scriptPaths(command) {
		queue = append(queue, pending{path: path, dir: cwd})
	}
	audits := []guardScriptAudit{}
	seen := map[string]bool{}
	root, err := filepath.EvalSymlinks(g.workspace)
	if err != nil {
		root = g.workspace
	}
	deny := func(rule, reason string) ([]guardScriptAudit, *guard.Decision) {
		return audits, &guard.Decision{Category: "script_review", Rule: rule, Reason: reason}
	}
	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		path := item.path
		if !filepath.IsAbs(path) {
			base := item.dir
			if base == "" {
				base = g.workspace
			}
			path = filepath.Join(base, path)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return deny("script_unreadable", "无法读取将被执行的脚本："+item.path)
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return deny("script_outside_workspace", "脚本位于任务工作区之外："+item.path)
		}
		if seen[resolved] {
			continue
		}
		if len(audits) >= 8 {
			return deny("script_limit", "脚本检查超过 8 个，未完整审查")
		}
		file, err := os.Open(resolved)
		if err != nil {
			return deny("script_unreadable", "无法打开脚本："+item.path)
		}
		info, statErr := file.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			file.Close()
			return deny("script_not_file", "脚本不是普通文件："+item.path)
		}
		raw, readErr := io.ReadAll(io.LimitReader(file, (256<<10)+1))
		file.Close()
		if readErr != nil {
			return deny("script_unreadable", "无法完整读取脚本："+item.path)
		}
		if len(raw) > 256<<10 {
			return deny("script_too_large", "脚本超过 256 KiB，未完整审查："+item.path)
		}
		seen[resolved] = true
		decision := g.engine.Evaluate(g.ctx, guard.Request{Command: string(raw), CWD: filepath.Dir(resolved), Module: g.module})
		audits = append(audits, guardScriptAudit{Path: rel, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Bytes: len(raw), Allowed: decision.Allow, Reviewed: decision.Reviewed, Rule: decision.Rule, Reason: decision.Reason, JudgeReason: decision.JudgeReason})
		if !decision.Allow {
			decision.Reason = "脚本 " + rel + "：" + decision.Reason
			return audits, &decision
		}
		nested := scriptPaths(string(raw))
		if len(nested) > 0 && item.depth >= maxGuardScriptDepth {
			return deny("script_depth_limit", "脚本嵌套达到检查上限，仍有未审查调用："+rel)
		}
		for _, path := range nested {
			queue = append(queue, pending{path: path, dir: filepath.Dir(resolved), depth: item.depth + 1})
		}
	}
	return audits, nil
}

func appendGuardLine(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("护栏审计文件不是普通文件")
		}
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.Write(append(raw, '\n'))
	return err
}

type guardTotals struct {
	Total    int
	Blocked  int
	Reviewed int
}

func taskGuardTotals(rt *RuntimeIntegration, projectID, taskID string) guardTotals {
	var totals guardTotals
	dir := filepath.Join(rt.store.Root, "guard", projectID, taskID)
	rows, err := os.ReadDir(dir)
	if err != nil {
		return totals
	}
	for _, row := range rows {
		if row.IsDir() || !strings.HasSuffix(row.Name(), ".jsonl") {
			continue
		}
		file, err := os.Open(filepath.Join(dir, row.Name()))
		if err != nil {
			continue
		}
		scan := bufio.NewScanner(file)
		scan.Buffer(make([]byte, 64<<10), 1<<20)
		for scan.Scan() {
			var entry guardAuditEntry
			if json.Unmarshal(scan.Bytes(), &entry) != nil {
				continue
			}
			totals.Total++
			if !entry.Allowed {
				totals.Blocked++
			}
			if entry.Reviewed {
				totals.Reviewed += max(1, entry.ReviewCount)
			}
		}
		file.Close()
	}
	return totals
}

func taskGuardSummary(rt *RuntimeIntegration, projectID, taskID string) (guardTotals, string) {
	totals := taskGuardTotals(rt, projectID, taskID)
	if totals.Total == 0 {
		return totals, ""
	}
	text := fmt.Sprintf("护栏审批请求 %d 次，硬规则/AI 拦截 %d 次，AI 复核 %d 次。审计明细以宿主护栏日志为准，可在护栏审计页面查询；任务工作区副本为 .guard/audit.jsonl。\n", totals.Total, totals.Blocked, totals.Reviewed)
	return totals, text
}
