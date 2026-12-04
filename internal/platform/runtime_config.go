package platform

import (
	"baiz/internal/modelapi"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// RuntimeItem stores encrypted references. Local configuration responses also
// hydrate original values; those response-only fields are cleared before saving.
type RuntimeItem struct {
	Token           string            `json:"token,omitempty"`
	Environment     map[string]string `json:"environment,omitempty"`
	AuthMode        string            `json:"auth_mode,omitempty"`
	EnvironmentRef  string            `json:"environment_ref,omitempty"`
	EnvironmentKeys []string          `json:"environment_keys,omitempty"`
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Enabled         bool              `json:"enabled"`
	Builtin         bool              `json:"builtin,omitempty"`
	BuiltinVersion  int               `json:"builtin_version,omitempty"`
	Optional        bool              `json:"optional,omitempty"`
	BaseURL         string            `json:"base_url,omitempty"`
	Model           string            `json:"model,omitempty"`
	ContextWindow   int               `json:"context_window,omitempty"`
	APIFormat       string            `json:"api_format,omitempty"`
	Vendor          string            `json:"vendor,omitempty"`
	MaxOutputTokens int               `json:"max_output_tokens,omitempty"`
	Transport       string            `json:"transport,omitempty"`
	Command         string            `json:"command,omitempty"`
	Args            []string          `json:"args,omitempty"`
	URL             string            `json:"url,omitempty"`
	Content         string            `json:"content,omitempty"`
	SourcePath      string            `json:"source_path,omitempty"`
	Role            string            `json:"role,omitempty"`
	SubagentOnly    bool              `json:"subagent_only,omitempty"`
	// Legacy binding fields are decoded for old task snapshots only. New configurations ignore them.
	SubagentIDs          []string `json:"subagent_ids,omitempty"`
	MCPIDs               []string `json:"mcp_ids,omitempty"`
	OptionalMCPIDs       []string `json:"optional_mcp_ids,omitempty"`
	SkillIDs             []string `json:"skill_ids,omitempty"`
	CredentialRef        string   `json:"credential_ref,omitempty"`
	CredentialConfigured bool     `json:"credential_configured"`
	UpdatedAt            string   `json:"updated_at"`
}
type RuntimeInput struct {
	Environment      *map[string]string `json:"environment"`
	ClearEnvironment bool               `json:"clear_environment"`
	RuntimeItem
	Token      string `json:"token"`
	ClearToken bool   `json:"clear_token"`
}
type ExecutionSelection struct {
	ProviderID    string `json:"provider_id"`
	AgentID       string `json:"agent_id"`
	ClientAgentID string `json:"client_agent_id,omitempty"`
	Network       bool   `json:"network"`
	GuardEnabled  *bool  `json:"guard_enabled,omitempty"`
	// Deprecated: accepted when decoding older clients and snapshots; no task deadline is applied.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// Missing switches in historical snapshots retain the original guarded mode.
func (s ExecutionSelection) guardEnabled() bool {
	return s.GuardEnabled == nil || *s.GuardEnabled
}

type RuntimeBundle struct {
	CapabilityMode string             `json:"capability_mode,omitempty"`
	Selection      ExecutionSelection `json:"selection"`
	Provider       RuntimeItem        `json:"provider"`
	Agent          RuntimeItem        `json:"agent"`
	Subagents      []RuntimeItem      `json:"subagents,omitempty"`
	MCP            []RuntimeItem      `json:"mcp"`
	Skills         []RuntimeItem      `json:"skills"`
	Warnings       []string           `json:"warnings,omitempty"`
}
type runtimeSecret struct {
	ID     string `json:"id"`
	Sealed []byte `json:"sealed"`
}

var runtimeID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// reservedIntelMCPID is generated per run and bound to the task; a managed
// record with the same ID would collide in the generated BaizAgent config.
const reservedIntelMCPID = "baiz_intel"

const (
	capabilityResearchAgentID = "capability-research"
	guardAuditorAgentID       = "guard-auditor"
)

func agentSubagentOnly(v RuntimeItem) bool {
	return v.SubagentOnly || v.ID == capabilityResearchAgentID || v.ID == guardAuditorAgentID || v.ID == intelRecorderAgentID || v.ID == reportWriterAgentID || v.ID == captureDoctorAgentID
}

func agentRole(v RuntimeItem) string {
	if v.Role == "orchestrator" {
		return "orchestrator"
	}
	return "specialist"
}

func runtimeKind(kind string) bool {
	return kind == "providers" || kind == "mcp" || kind == "skills" || kind == "agents"
}
func secureEndpoint(value string) bool {
	u, e := url.Parse(value)
	return e == nil && u.Host != "" && u.User == nil && u.Fragment == "" && u.RawQuery == "" && (u.Scheme == "https" || u.Scheme == "http" && loopbackHost(u.Hostname()))
}
func (s *Store) putRuntimeSecret(tx *sql.Tx, value string) (string, error) {
	ref := id("runtime_secret")
	nonce := make([]byte, s.aead.NonceSize())
	if _, e := rand.Read(nonce); e != nil {
		return "", e
	}
	sealed := s.aead.Seal(nonce, nonce, []byte(value), []byte(ref))
	return ref, save(tx, "runtime_secret", ref, runtimeSecret{ref, sealed})
}
func (s *Store) runtimeSecret(tx *sql.Tx, ref string) (string, error) {
	if ref == "" {
		return "", nil
	}
	v, e := get[runtimeSecret](tx, "runtime_secret", ref)
	if e != nil {
		return "", e
	}
	if len(v.Sealed) < s.aead.NonceSize() {
		return "", fmt.Errorf("运行时凭证损坏")
	}
	n := s.aead.NonceSize()
	plain, e := s.aead.Open(nil, v.Sealed[:n], v.Sealed[n:], []byte(ref))
	if e != nil {
		return "", fmt.Errorf("运行时凭证解密失败")
	}
	return string(plain), nil
}
func (s *Store) currentProviderToken(tx *sql.Tx, frozen RuntimeItem) (string, error) {
	if frozen.ID == "" {
		return "", bad("任务缺少模型服务标识，不能使用快照凭证")
	}
	current, err := get[RuntimeItem](tx, "runtime_providers", "runtime_providers:"+frozen.ID)
	if err != nil {
		return "", err
	}
	if !current.Enabled || !current.CredentialConfigured || current.CredentialRef == "" {
		return "", bad("模型服务已禁用或未配置凭证，不使用旧 Key")
	}
	if modelapi.BaseURL(current.BaseURL) != modelapi.BaseURL(frozen.BaseURL) || modelapi.Format(current.APIFormat) != modelapi.Format(frozen.APIFormat) || modelapi.EffectiveAuth(current.AuthMode, current.APIFormat) != modelapi.EffectiveAuth(frozen.AuthMode, frozen.APIFormat) {
		return "", bad("模型服务地址、协议或认证方式已变更，不能对旧配置使用新 Key")
	}
	return s.runtimeSecret(tx, current.CredentialRef)
}
func (s *Store) validateRuntimeSecrets() error {
	return s.transaction(func(tx *sql.Tx) error {
		items, e := list[runtimeSecret](tx, "runtime_secret")
		if e != nil {
			return e
		}
		for _, v := range items {
			if _, e = s.runtimeSecret(tx, v.ID); e != nil {
				return e
			}
		}
		return nil
	})
}
func (s *Store) RuntimeConfig() (map[string][]RuntimeItem, error) {
	out := map[string][]RuntimeItem{}
	e := s.transaction(func(tx *sql.Tx) error {
		for _, kind := range []string{"providers", "mcp", "skills", "agents"} {
			v, e := list[RuntimeItem](tx, "runtime_"+kind)
			if e != nil {
				return e
			}
			for i := range v {
				v[i] = withoutBindings(v[i])
				v[i], e = runtimeItemOriginalValues(tx, s, v[i])
				if e != nil {
					return e
				}
				if kind == "agents" {
					v[i].SubagentOnly = agentSubagentOnly(v[i])
				}
			}
			out[kind] = v
		}
		return nil
	})
	return out, e
}
func (s *Store) SaveRuntime(kind string, input RuntimeInput) (RuntimeItem, error) {
	input.Token = strings.TrimSpace(input.Token)
	v := input.RuntimeItem
	v.Token = ""
	v.Environment = nil
	v.ID = strings.TrimSpace(v.ID)
	v.Name = strings.TrimSpace(v.Name)
	if !runtimeKind(kind) || !runtimeID.MatchString(v.ID) || v.Name == "" || len(v.Name) > 160 {
		return v, bad("名称必填；ID 使用小写字母开头的字母、数字、下划线或短横线（最多 64 字符）")
	}
	if len(input.Token) > 16000 || strings.ContainsAny(input.Token, "\x00\r\n") {
		return v, bad("凭证格式无效")
	}
	// Never accept a caller-supplied reference to another encrypted secret,
	// nor let a client self-declare a record as builtin or optional.
	v.EnvironmentRef = ""
	v.EnvironmentKeys = nil
	v.CredentialRef = ""
	v.CredentialConfigured = false
	v.Builtin = false
	v.BuiltinVersion = 0
	v.Optional = false
	v.SubagentOnly = kind == "agents" && (v.ID == capabilityResearchAgentID || v.ID == guardAuditorAgentID || v.ID == intelRecorderAgentID || v.ID == reportWriterAgentID || v.ID == captureDoctorAgentID)
	v = withoutBindings(v)
	if kind != "providers" {
		v.ContextWindow = 0
		v.APIFormat = ""
		v.Vendor = ""
		v.MaxOutputTokens = 0
		v.AuthMode = ""
	}
	if kind != "agents" {
		v.Role = ""
	} else {
		switch v.Role {
		case "":
			v.Role = "specialist"
		case "specialist", "orchestrator":
		default:
			return v, bad("Agent 角色仅支持 orchestrator / specialist")
		}
	}

	switch kind {
	case "providers":
		if len(v.Vendor) > 64 {
			return v, bad("服务商标识过长")
		}
		v.BaseURL = modelapi.BaseURL(v.BaseURL)
		v.APIFormat = modelapi.Format(v.APIFormat)
		v.AuthMode = modelapi.AuthMode(v.AuthMode)
		if !modelapi.ValidAuthMode(v.AuthMode) || (v.APIFormat == modelapi.Responses && modelapi.EffectiveAuth(v.AuthMode, v.APIFormat) != "bearer") {
			return v, bad("鉴权方式无效；Responses 使用 Bearer，其余协议可选择 Bearer 或 X-API-Key")
		}
		if !modelapi.ValidFormat(v.APIFormat) {
			return v, bad("API 协议仅支持 Responses、Chat Completions 或 Anthropic Messages")
		}
		if v.MaxOutputTokens < 0 || v.MaxOutputTokens > 1000000 {
			return v, bad("最大输出 tokens 必须为 0–1000000")
		}
		if !secureEndpoint(v.BaseURL) || v.Model == "" || len(v.Model) > 200 {
			return v, bad("Provider 需要 HTTPS Base URL 和模型 ID；本地服务允许 loopback HTTP")
		}
		if v.ContextWindow != 0 && (v.ContextWindow < 1000 || v.ContextWindow > 10000000) {
			return v, bad("上下文窗口需为 1000–10000000 tokens；留空使用 BaizAgent 默认")
		}
	case "mcp":
		if v.ID == reservedIntelMCPID {
			return v, bad("MCP ID「" + reservedIntelMCPID + "」为任务内置情报服务保留")
		}
		if v.Transport == "http" {
			if !secureEndpoint(v.URL) {
				return v, bad("HTTP MCP 地址无效")
			}
		} else if v.Transport == "stdio" {
			if v.Command == "" || len(v.Command) > 2000 || strings.ContainsAny(v.Command, "\x00\r\n") {
				return v, bad("stdio MCP 需要可执行程序，参数单独填写")
			}
			if len(v.Args) > 64 {
				return v, bad("MCP 参数过多")
			}
			for _, a := range v.Args {
				if len(a) > 4000 || strings.ContainsRune(a, 0) {
					return v, bad("MCP 参数无效")
				}
			}
			if input.Token != "" {
				return v, bad("Bearer Token 仅适用于 HTTP MCP")
			}
		} else {
			return v, bad("MCP transport 仅支持 stdio / http")
		}
	case "skills", "agents":
		if v.SourcePath != "" {
			if !filepath.IsAbs(v.SourcePath) {
				return v, bad("导入路径必须为本机绝对路径")
			}
			source := v.SourcePath
			if kind == "skills" {
				source = filepath.Join(source, "SKILL.md")
			}
			info, e := os.Lstat(source)
			if e != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
				return v, bad("来源必须为可读取的普通 Markdown 文件，最大 1 MiB")
			}
			b, e := os.ReadFile(source)
			if e != nil {
				return v, e
			}
			v.Content = string(b)
		}
		if strings.TrimSpace(v.Content) == "" || len(v.Content) > 1<<20 {
			return v, bad("Skill / Agent 正文必填，最大 1 MiB")
		}
		if kind == "skills" && v.SourcePath != "" {
			root := filepath.Join(s.Root, "managed-skills", id("bundle"))
			if e := copySkill(v.SourcePath, root); e != nil {
				os.RemoveAll(root)
				return v, e
			}
			v.SourcePath = root
		}
	}
	content := strings.TrimSpace(v.Content)
	if kind == "skills" && !strings.HasPrefix(content, "---\n") && !strings.HasPrefix(content, "---\r\n") {
		v.Content = "---\nname: " + v.ID + "\ndescription: " + tomlString(v.Name) + "\n---\n\n" + v.Content
	}
	e := s.transaction(func(tx *sql.Tx) error {
		prev, e := get[RuntimeItem](tx, "runtime_"+kind, "runtime_"+kind+":"+v.ID)
		if e != nil && e != errNotFound {
			return e
		}
		if kind == "providers" && prev.CredentialConfigured && input.Token == "" && !input.ClearToken && (modelapi.BaseURL(prev.BaseURL) != v.BaseURL || modelapi.Format(prev.APIFormat) != v.APIFormat || modelapi.EffectiveAuth(prev.AuthMode, prev.APIFormat) != modelapi.EffectiveAuth(v.AuthMode, v.APIFormat)) {
			return bad("服务地址或 API 协议已变更，请重新输入 Key 后保存")
		}
		// Builtin provenance and optional-MCP policy are owned by the seeder.
		v.Builtin = prev.Builtin
		v.BuiltinVersion = prev.BuiltinVersion
		if kind == "mcp" {
			v.Optional = prev.Optional
		}
		if kind == "skills" && v.SourcePath == "" {
			v.SourcePath = prev.SourcePath
		}
		v.CredentialRef = prev.CredentialRef
		if kind == "mcp" {
			v.EnvironmentRef = prev.EnvironmentRef
			v.EnvironmentKeys = prev.EnvironmentKeys
			if input.ClearEnvironment {
				v.EnvironmentRef = ""
				v.EnvironmentKeys = nil
			}
			if input.Environment != nil && !input.ClearEnvironment {
				if v.Transport != "stdio" || len(*input.Environment) > 32 {
					return bad("环境变量仅用于 stdio MCP，最多 32 项")
				}
				v.EnvironmentKeys = []string{}
				for key, value := range *input.Environment {
					if !regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`).MatchString(key) || key == "PATH" || key == "HOME" || key == "BAIZ2_AGENT_HOME" || (strings.HasPrefix(key, "BAIZ2_") || strings.HasPrefix(key, "BAIZ_")) || strings.HasPrefix(key, "DYLD_") || strings.HasPrefix(key, "LD_") || strings.ContainsRune(value, 0) || len(value) > 16000 {
						return bad("MCP 环境变量名或内容无效，不支持覆盖主机路径与加载器设置")
					}
					v.EnvironmentKeys = append(v.EnvironmentKeys, key)
				}
				sort.Strings(v.EnvironmentKeys)
				raw, _ := json.Marshal(input.Environment)
				v.EnvironmentRef, e = s.putRuntimeSecret(tx, string(raw))
				if e != nil {
					return e
				}
			}
		}
		if input.ClearToken {
			v.CredentialRef = ""
		} else if input.Token != "" {
			v.CredentialRef, e = s.putRuntimeSecret(tx, input.Token)
			if e != nil {
				return e
			}
		}
		v.CredentialConfigured = v.CredentialRef != ""
		v.UpdatedAt = now()

		return save(tx, "runtime_"+kind, "runtime_"+kind+":"+v.ID, v)
	})
	if e != nil {
		return v, e
	}
	e = s.transaction(func(tx *sql.Tx) error { var err error; v, err = runtimeItemOriginalValues(tx, s, v); return err })
	return v, e
}
func copySkill(source, dest string) error {
	count, total := 0, int64(0)
	return filepath.WalkDir(source, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(source, p)
		if e != nil {
			return e
		}
		if d.Type()&os.ModeSymlink != 0 {
			return bad("Skill 目录不允许符号链接")
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0700)
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		count++
		total += info.Size()
		if !info.Mode().IsRegular() || count > 256 || total > 8<<20 {
			return bad("Skill 限制为 256 个普通文件，总计 8 MiB")
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		mode := fs.FileMode(0600)
		if info.Mode()&0111 != 0 {
			mode = 0700
		}
		return os.WriteFile(target, b, mode)
	})
}

// Resolve automatic roots on the server so API callers and the form use the
// same per-direction defaults. The enabled catalog remains available to AI.
func runtimeSnapshotForDirection(tx *sql.Tx, sel ExecutionSelection, module string) (*RuntimeBundle, error) {
	if module == "both" {
		module = "backend"
	}
	warning := ""
	if sel.AgentID == "" {
		defaultID := "server-lead"
		if module == "reverse" {
			defaultID = "client-lead"
		}
		agent, err := get[RuntimeItem](tx, "runtime_agents", "runtime_agents:"+defaultID)
		if err != nil && err != errNotFound {
			return nil, err
		}
		if err == nil && agent.Enabled && !agentSubagentOnly(agent) {
			sel.AgentID = defaultID
		} else {
			warning = moduleName(module) + "内置总览未安装或未启用，本次使用平台审计指令自主编排；可在设置中恢复内置角色。"
		}
	}
	bundle, err := runtimeSnapshot(tx, sel)
	if err == nil && warning != "" {
		bundle.Warnings = append(bundle.Warnings, warning)
	}
	return bundle, err
}

func runtimeSnapshot(tx *sql.Tx, sel ExecutionSelection) (*RuntimeBundle, error) {
	// Do not freeze the retired per-task time limit, including values from old clients.
	sel.TimeoutSeconds = 0
	enabled := sel.guardEnabled()
	sel.GuardEnabled = &enabled
	b := &RuntimeBundle{Selection: sel, MCP: []RuntimeItem{}, Skills: []RuntimeItem{}}
	var e error
	b.Provider, e = get[RuntimeItem](tx, "runtime_providers", "runtime_providers:"+sel.ProviderID)
	if e != nil || !b.Provider.Enabled || !b.Provider.CredentialConfigured {
		return nil, bad("请选择已启用且已配置凭证的 Provider")
	}
	if sel.AgentID != "" {
		b.Agent, e = get[RuntimeItem](tx, "runtime_agents", "runtime_agents:"+sel.AgentID)
		if e != nil || !b.Agent.Enabled {
			return nil, bad("Agent 不存在或已禁用")
		}
		if agentSubagentOnly(b.Agent) {
			return nil, bad("该角色仅作为任务过程中的子 Agent，请选择任务主 Agent")
		}
	}
	// Freeze the entire enabled catalog, independent of role bindings. AI
	// chooses which capabilities to use; future configuration edits do not
	// change this task's available capabilities.
	b.CapabilityMode = "auto"
	b.Agent = withoutBindings(b.Agent)
	for _, kind := range []string{"agents", "mcp", "skills"} {
		items, err := list[RuntimeItem](tx, "runtime_"+kind)
		if err != nil {
			return nil, err
		}
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		for _, item := range items {
			if !item.Enabled {
				continue
			}
			item = withoutBindings(item)
			switch kind {
			case "agents":
				item.SubagentOnly = agentSubagentOnly(item)
				if item.ID != b.Agent.ID {
					b.Subagents = append(b.Subagents, item)
				}
			case "mcp":
				b.MCP = append(b.MCP, item)
			case "skills":
				b.Skills = append(b.Skills, item)
			}
		}
	}

	return b, nil
}

// runtimeForModule resolves the snapshot for a queue module. Tasks created
// before per-direction selection have no ClientRuntime and fall back to the
// single snapshot.
func runtimeForModule(t Task, module string) *RuntimeBundle {
	if module == "validation" {
		return t.ValidationRuntime
	}
	if module == "reverse" && t.ClientRuntime != nil {
		return t.ClientRuntime
	}
	return t.Runtime
}
func (s *Store) registerRuntimeRoutes(mux *http.ServeMux) {
	s.registerRuntimeLimits(mux)
	mux.HandleFunc("GET /api/runtime/config", func(w http.ResponseWriter, r *http.Request) { v, e := s.RuntimeConfig(); respond(w, 200, v, e) })
	mux.HandleFunc("PUT /api/runtime/config/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input RuntimeInput
		if !jsonBody(w, r, &input) {
			return
		}
		input.ID = r.PathValue("id")
		v, e := s.SaveRuntime(r.PathValue("kind"), input)
		respond(w, 200, v, e)
	})
	mux.HandleFunc("DELETE /api/runtime/config/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
		kind := r.PathValue("kind")
		if !runtimeKind(kind) {
			respond(w, 200, nil, errNotFound)
			return
		}
		deleted := false
		e := s.transaction(func(tx *sql.Tx) error {
			ref := r.PathValue("id")
			result, e := tx.Exec("DELETE FROM records WHERE id=? AND kind=?", "runtime_"+kind+":"+ref, "runtime_"+kind)
			if e != nil {
				return e
			}
			n, e := result.RowsAffected()
			deleted = e == nil && n > 0
			return e
		})
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		respond(w, 200, map[string]bool{"deleted": deleted}, nil)
	})
}

func conflict(message string) error { return &Error{409, message} }

// withoutBindings normalizes managed configurations while leaving persisted
// historical task snapshots untouched.
func withoutBindings(v RuntimeItem) RuntimeItem {
	v.SubagentIDs = nil
	v.MCPIDs = nil
	v.OptionalMCPIDs = nil
	v.SkillIDs = nil
	return v
}

// JSON strings are also TOML basic strings for this constrained, single-line data.
func tomlString(value string) string { b, _ := json.Marshal(value); return string(b) }
