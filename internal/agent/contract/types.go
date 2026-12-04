package contract

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"time"
)

func ID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

type Usage struct {
	Input     int64 `json:"input_tokens"`
	Output    int64 `json:"output_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
	Total     int64 `json:"total_tokens"`
}

func (u *Usage) Add(v Usage) {
	u.Input += v.Input
	u.Output += v.Output
	u.Cached += v.Cached
	u.Reasoning += v.Reasoning
	u.Total += v.Total
}

type Call struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}
type Message struct {
	Native    []json.RawMessage `json:"native,omitempty"`
	Reasoning string            `json:"-"`
	Role      string            `json:"role"`
	Text      string            `json:"text,omitempty"`
	Calls     []Call            `json:"calls,omitempty"`
	CallID    string            `json:"call_id,omitempty"`
	Content   any               `json:"content,omitempty"`
}
type Tool struct {
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	Schema         map[string]any `json:"schema"`
	ReadOnly       bool           `json:"read_only"`
	ConcurrentSafe bool           `json:"concurrent_safe"`
	Resource       string         `json:"resource,omitempty"`
}
type Request struct {
	System    string
	Messages  []Message
	Tools     []Tool
	MaxOutput int
}
type Response struct {
	Native     []json.RawMessage
	Reasoning  string `json:"-"`
	Text       string
	Calls      []Call
	Usage      Usage
	Incomplete bool
}
type Provider interface {
	Stream(context.Context, Request, func(string) error) (Response, error)
}
type Event struct {
	ID        int64           `json:"id"`
	SessionID string          `json:"session_id"`
	Sequence  int64           `json:"sequence"`
	Kind      string          `json:"kind"`
	At        string          `json:"at"`
	Data      json.RawMessage `json:"data"`
}
type State struct {
	LoadedTools     []string          `json:"loaded_tools,omitempty"`
	ContextCold     map[string]int    `json:"context_cold,omitempty"`
	ContextVersions map[string]string `json:"context_versions,omitempty"`
	ContextPath     string            `json:"context_path,omitempty"`
	AssignmentID    string            `json:"assignment_id,omitempty"`
	Delivered       map[string]int64  `json:"delivered_children,omitempty"`
	RoleID          string            `json:"role_id,omitempty"`
	ID              string            `json:"id"`
	ParentID        string            `json:"parent_id,omitempty"`
	TraceID         string            `json:"trace_id"`
	TaskID          string            `json:"task_id,omitempty"`
	TurnID          string            `json:"turn_id"`
	Phase           string            `json:"phase"`
	Revision        int64             `json:"revision"`
	Generation      int64             `json:"generation"`
	Messages        []Message         `json:"messages"`
	Usage           Usage             `json:"usage"`
	Pending         []Call            `json:"pending,omitempty"`
	Dispatching     string            `json:"dispatching,omitempty"`
	Error           string            `json:"error,omitempty"`
	StartedAt       time.Time         `json:"started_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}
type ToolResult struct {
	Text    string
	Content any
	Error   bool
}
type Executor interface {
	Execute(context.Context, Call) (ToolResult, error)
}
