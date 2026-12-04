// Package agent adapts the native session engine to the workbench observation API.
package agent

import (
	agentcontext "baiz/internal/agent/context"
	"baiz/internal/agent/contract"
	"context"
	"encoding/json"
	"strings"
	"time"
)

type TokenUsage = contract.Usage
type Provider = contract.Provider
type MCPServer struct {
	ID, Transport, Command, URL, Token string
	Args, Env                          []string
	Optional                           bool
}
type Role struct{ ID, Name, Instructions string }
type Spec struct {
	// Snapshot is a historical, complete model boundary for explanatory sessions.
	// NoTools still prevents every new tool call from being executed.
	Snapshot       *contract.Request
	Relations      func(context.Context) ([]agentcontext.RelationNode, error)
	onActivity     func()
	IdleTimeout    time.Duration
	NoTools        bool
	StatusOnCancel func() string
	AssignmentID   string
	RoleID         string
	// MaxDepth < 0 permits delegation without a role-based depth restriction.
	MaxDepth                                               int
	Workspace, Home, Model, Prompt, ThreadID               string
	Env                                                    []string
	Network, GuardDisabled                                 bool
	RequireToolGuard                                       bool
	System, Database, TaskID, TraceID                      string
	Provider                                               Provider
	Servers                                                []MCPServer
	Roles                                                  []Role
	ContextWindow, MaxOutput, Concurrency, ToolConcurrency int
	ParentID                                               string
	Depth                                                  int
}
type MessageObservation struct {
	ThreadID, TurnID, ItemID, Text string
	Completed                      bool
}
type CommandObservation struct {
	ID, ThreadID, Command, CWD, Output string
	ExitCode                           *int
}
type OperationObservation struct {
	ID, ThreadID, Type, Phase, Status, Command, CWD, Server, Tool string
	Arguments, Changes, Error                                     json.RawMessage
}
type SubagentEvent struct{ AssignmentID, Prompt, Tool, ThreadID, ParentThreadID, Role, Nickname, Kind, Status, Text string }
type ContextItem struct{ Role, Text string }
type ApprovalRequest struct {
	Method, Kind, ThreadID, TurnID, ItemID, Command, CWD, Reason, CommandKind string
	AdditionalPermissions, NetworkApprovalContext                             json.RawMessage
	AvailableDecisions                                                        []json.RawMessage
	GuardInputSHA256                                                          string
	GuardInputPath                                                            string
}

func (r ApprovalRequest) CommandRefusal() string {
	if r.CommandKind != "" && r.CommandKind != "command" {
		return "不支持的命令子类型"
	}
	if strings.TrimSpace(r.Command) == "" {
		return "命令为空"
	}
	for _, p := range []json.RawMessage{r.AdditionalPermissions, r.NetworkApprovalContext} {
		if len(p) > 0 && string(p) != "null" {
			return "禁止隐式提升权限"
		}
	}
	return ""
}

type ApprovalDecision struct {
	Allow          bool   `json:"allow"`
	Reason         string `json:"reason"`
	Origin         string `json:"origin,omitempty"`
	Rule           string `json:"rule,omitempty"`
	Domain         string `json:"domain,omitempty"`
	PolicyRevision int    `json:"policy_revision,omitempty"`
	PolicyDigest   string `json:"policy_digest,omitempty"`
	Status         string `json:"status,omitempty"`
}

type ToolUseRequest struct {
	Tool       string          `json:"tool"`
	Server     string          `json:"server,omitempty"`
	RemoteTool string          `json:"remote_tool,omitempty"`
	TaskID     string          `json:"task_id"`
	ThreadID   string          `json:"thread_id"`
	TurnID     string          `json:"turn_id"`
	CallID     string          `json:"call_id"`
	CWD        string          `json:"cwd"`
	Arguments  json.RawMessage `json:"arguments"`
	Platform   bool            `json:"platform"`
}

type Callbacks struct {
	Phase           func(threadID, phase string) error
	Relations       func(context.Context) ([]agentcontext.RelationNode, error)
	Message         func(MessageObservation) error
	Usage           func(string, TokenUsage) error
	Operation       func(OperationObservation) error
	Command         func(CommandObservation) error
	Thread          func(string) error
	Event           func(string, string) error
	Subagent        func(SubagentEvent) error
	Approve         func(ApprovalRequest) (ApprovalDecision, error)
	BeforeTool      func(context.Context, ToolUseRequest) (ApprovalDecision, error)
	Compacted       func(string) (string, error)
	CompactionItems func(string) ([]ContextItem, error)
}
type Runner func(context.Context, Spec, Callbacks) (string, error)
