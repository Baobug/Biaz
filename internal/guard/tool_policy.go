package guard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

type ToolRequest struct {
	AuthorizedScope                                                 []string
	Tool, Server, RemoteTool, TaskID, ThreadID, TurnID, CallID, CWD string
	Arguments                                                       json.RawMessage
	Platform                                                        bool // Set by the runtime's in-process transport, never model input.
}

var commandMethods = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(?:--request(?:\s+|=)|-X\s*)(?:['"])?([A-Z]+)`),
	regexp.MustCompile(`(?i)\b(?:method|httpmethod|http_method)\s*(?::=|:|=)\s*['"]([A-Z]+)['"]`),
	regexp.MustCompile(`(?im)^\s*([A-Z]+)\s+\S+\s+HTTP/\d`),
	regexp.MustCompile(`(?i)(?:^|[\s;&|(])(?:http|https|xh)\s+['"]?([A-Z]+)\s+`),
	regexp.MustCompile(`(?i)\b(?:requests|httpx|session|client)\.(put|patch|delete)\s*\(`),
	regexp.MustCompile(`(?i)--method(?:\s+|=)['"]?([A-Z]+)`),
}

func (e *Engine) blockedCommandMethod(command string) *Decision {
	for _, pattern := range commandMethods {
		for _, match := range pattern.FindAllStringSubmatch(command, -1) {
			if e.policy.BlocksMethod(match[1]) {
				category := "server_mutation"
				if strings.EqualFold(match[1], "DELETE") {
					category = "delete_method"
				}
				decision := blocked(category, "blocked_http_method", "任务服务端策略禁止 HTTP 方法 "+strings.ToUpper(match[1]))
				return &decision
			}
		}
	}
	return nil
}

func (e *Engine) evaluateHTTP(ctx context.Context, method, target string, headers http.Header) Decision {
	decision := e.checkHTTPMethods(method, target, headers)
	if !decision.Allow {
		return decision
	}
	// Evaluate endpoint semantics without interpreting headers/body as shell code.
	command := "curl --request " + strings.ToUpper(method) + " --url '" + strings.ReplaceAll(target, "'", "'\\''") + "'"
	if reason, ok := deleteEndpointReason(strings.ToLower(command)); ok {
		return e.review(ctx, Request{Command: command, Policy: &e.policy}, "delete_endpoint", reason)
	}
	return Decision{Allow: true, Rule: "http_policy_allow"}
}

func (e *Engine) checkHTTPMethods(method, target string, headers http.Header) Decision {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		return blocked("server_http", "invalid_http_method", "缺少真实 HTTP 方法")
	}
	for _, ch := range method {
		if ch < 'A' || ch > 'Z' {
			return blocked("server_http", "invalid_http_method", "HTTP 方法包含无法核实的字符")
		}
	}
	if err := e.policy.Validate(e.policy.TaskID); err != nil {
		return blocked("policy", "invalid_policy", err.Error())
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return blocked("server_http", "invalid_http_target", "无法确认实际 HTTP(S) 目标")
	}
	methods := []string{method}
	for _, key := range []string{"X-HTTP-Method-Override", "X-Method-Override", "X-HTTP-Method"} {
		methods = append(methods, headers.Values(key)...)
	}
	for _, key := range []string{"_method", "http_method"} {
		methods = append(methods, u.Query().Get(key))
	}
	for _, value := range methods {
		for _, ch := range strings.ToUpper(strings.TrimSpace(value)) {
			if ch < 'A' || ch > 'Z' {
				return blocked("server_http", "invalid_method_override", "无法核实方法覆盖参数")
			}
		}
		if value != "" && e.policy.BlocksMethod(value) {
			return blocked("server_mutation", "blocked_http_method", "任务服务端策略禁止 HTTP 方法 "+strings.ToUpper(value))
		}
	}
	return Decision{Allow: true, Rule: "http_method_allow"}
}

func (e *Engine) CheckHTTPMethods(method, target string, headers http.Header) Decision {
	decision := e.checkHTTPMethods(method, target, headers)
	decision.Origin, decision.Domain, decision.PolicyRevision, decision.PolicyDigest = "platform_guard", "server_http", e.policy.Revision, e.policy.Digest
	return decision
}

func (e *Engine) EvaluateHTTP(ctx context.Context, method, target string, headers http.Header) Decision {
	decision := e.evaluateHTTP(ctx, method, target, headers)
	decision.Origin, decision.Domain, decision.PolicyRevision, decision.PolicyDigest = "platform_guard", "server_http", e.policy.Revision, e.policy.Digest
	return decision
}

func toolString(arguments map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(arguments[key], &value)
	return value
}

func ToolHTTPTarget(arguments json.RawMessage) (string, string) {
	var args map[string]json.RawMessage
	_ = json.Unmarshal(arguments, &args)
	if nested := args["request"]; len(nested) > 0 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(nested, &fields) == nil {
			args = fields
		}
	}
	target := toolString(args, "url")
	if target == "" {
		target = toolString(args, "endpoint")
	}
	method := toolString(args, "method")
	if !structuredHTTPMethod(method) {
		return "", ""
	}
	return method, target
}

// This identifies an HTTP-shaped input, not a permission allowlist. RPC names
// and custom verbs still enter the opaque-effect review with complete input.
func structuredHTTPMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "TRACE":
		return true
	}
	return false
}

func toolHTTPHeaders(args map[string]json.RawMessage) (http.Header, error) {
	header := http.Header{}
	if len(args["headers"]) == 0 {
		return header, nil
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(args["headers"], &values); err != nil {
		return nil, err
	}
	for key, raw := range values {
		var one string
		if json.Unmarshal(raw, &one) == nil {
			header.Set(key, one)
			continue
		}
		var many []string
		if err := json.Unmarshal(raw, &many); err != nil {
			return nil, err
		}
		for _, value := range many {
			header.Add(key, value)
		}
	}
	return header, nil
}

func (e *Engine) EvaluateTool(ctx context.Context, request ToolRequest) Decision {
	decision := e.evaluateTool(ctx, request)
	decision.Origin, decision.PolicyRevision, decision.PolicyDigest = "platform_guard", e.policy.Revision, e.policy.Digest
	return decision
}

func (e *Engine) evaluateTool(ctx context.Context, r ToolRequest) Decision {
	if err := e.policy.Validate(e.policy.TaskID); err != nil {
		return blocked("policy", "invalid_policy", err.Error())
	}
	if r.TaskID != e.policy.TaskID {
		return blocked("policy", "task_mismatch", "工具调用与任务策略归属不匹配")
	}
	if !json.Valid(r.Arguments) {
		return blocked("policy", "invalid_arguments", "工具参数不是完整 JSON")
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal(r.Arguments, &args); err != nil {
		return blocked("policy", "invalid_arguments", "工具参数必须为对象")
	}
	if r.Server == "" {
		if r.Tool == "shell" {
			decision := e.Evaluate(ctx, Request{Command: toolString(args, "command"), CWD: r.CWD, Module: "", ThreadID: r.ThreadID, TurnID: r.TurnID})
			decision.Domain = "command"
			return decision
		}
		if r.Tool == "web_fetch" {
			return e.EvaluateHTTP(ctx, http.MethodGet, toolString(args, "url"), nil)
		}
		return Decision{Allow: true, Domain: "workspace_or_control", Rule: "native_domain_allow", Reason: "本机产出/读取/调度遵循原路径、联网与生命周期校验"}
	}
	if r.Platform {
		if r.RemoteTool == "traffic_replay" {
			method, target := toolString(args, "method"), toolString(args, "url")
			if method != "" && e.policy.BlocksMethod(method) {
				return blocked("server_http", "blocked_http_method", "任务服务端策略禁止 HTTP 方法 "+strings.ToUpper(method))
			}
			if method != "" && target != "" {
				headers, err := toolHTTPHeaders(args)
				if err != nil {
					return blocked("server_http", "invalid_headers", "无法完整核实 HTTP Header")
				}
				return e.EvaluateHTTP(ctx, method, target, headers)
			}
			return Decision{Allow: true, Domain: "server_http", Rule: "resolved_replay_guard", Reason: "实际请求由宿主按真实流量解析后再次应用相同策略"}
		}
		return Decision{Allow: true, Domain: "platform_tool", Rule: "platform_domain_allow", Reason: "受控平台工具保留设备、探针、任务归属及路径校验"}
	}
	for _, key := range []string{"command", "cmd"} {
		if command := toolString(args, key); command != "" {
			decision := e.Evaluate(ctx, Request{Command: command, CWD: r.CWD, ThreadID: r.ThreadID, TurnID: r.TurnID, AuthorizedScope: r.AuthorizedScope})
			if decision.Allow && decision.Rule != "read_only" && !decision.Reviewed {
				decision = e.review(ctx, Request{Command: command, Tool: r.Server + " / " + r.RemoteTool, Arguments: r.Arguments, CWD: r.CWD, Policy: &e.policy, AuthorizedScope: r.AuthorizedScope}, "external_command", "外部命令的执行环境或脚本内容需核实")
			}
			decision.Domain = "external_command"
			return decision
		}
	}
	if nested := args["request"]; len(nested) > 0 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(nested, &fields) == nil {
			args = fields
		}
	}
	method, target := toolString(args, "method"), toolString(args, "url")
	if target == "" {
		target = toolString(args, "endpoint")
	}
	if structuredHTTPMethod(method) && target != "" {
		headers, err := toolHTTPHeaders(args)
		if err != nil {
			return blocked("server_http", "invalid_headers", "无法完整核实 HTTP Header")
		}
		return e.EvaluateHTTP(ctx, method, target, headers)
	}
	// Neither MCP names nor readOnlyHint prove the operation's actual effects.
	req := Request{Tool: r.Server + " / " + r.RemoteTool, Arguments: r.Arguments, CWD: r.CWD, ThreadID: r.ThreadID, TurnID: r.TurnID, Policy: &e.policy, AuthorizedScope: r.AuthorizedScope}
	decision := e.review(ctx, req, "external_tool", "外部工具的作用无法由已知结构确认，需复核完整参数")
	decision.Domain = "external_tool"
	return decision
}

func DecisionMessage(decision Decision) string {
	return fmt.Sprintf("【Baiz 平台管控·非目标防御】%s；origin=platform_guard；policy.v%d；本次调用未执行，不构成目标响应。", decision.Reason, decision.PolicyRevision)
}
