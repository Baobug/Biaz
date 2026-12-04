package platform

import (
	"baiz/internal/guard"
	"fmt"
	"sort"
	"strings"
)

func jadxCLIPolicy(tc Toolchain) string {
	text := "\n\n## 反编译与已启用工具\n优先使用 decompile_start / decompile_status 复用宿主托管的 JADX CLI 产物，避免重复反编译和 JVM 竞争。已启用的其他 MCP（包括 JADX GUI 桥）与本机工具同样可由主、子 Agent 按需使用；不因角色或测试方向隐藏工具。按问题选择类、DEX、smali、资源或原生分析，记录实际工具与产物引用。部分源码可读时继续分析缺口，不为进度百分比反复启动全量任务。\n"
	if tc.JadxCLIReady() {
		text += "宿主托管 JADX CLI 与 JDK 已就绪。\n"
	} else {
		text += "当前未检测到宿主 JADX CLI，可选择其他实际可用工具，确实无法执行时记录具体阻塞。\n"
	}
	return text
}

// Execution roles share one catalog; host postprocessors are invoked through
// their public task tools instead of recursively spawning archival/audit jobs.
func taskExecutionRoles(b *RuntimeBundle) []RuntimeItem {
	roles := []RuntimeItem{}
	seen := map[string]bool{}
	candidates := append([]RuntimeItem(nil), b.Subagents...)
	candidates = append(candidates, b.Agent)
	for _, role := range candidates {
		if role.ID == "" || role.ID == guardAuditorAgentID || role.ID == intelRecorderAgentID || role.ID == reportWriterAgentID || role.ID == unpackAgentID || role.ID == captureDoctorAgentID || seen[role.ID] {
			continue
		}
		seen[role.ID] = true
		roles = append(roles, role)
	}
	sort.Slice(roles, func(i, j int) bool { return roles[i].ID < roles[j].ID })
	return roles
}

// capabilityPolicy is appended after role content, including customized and
// pre-v3 roles, so stale hand-written allowlists cannot override the catalog.
func capabilityPolicy(b *RuntimeBundle, child bool) string {
	roles := taskExecutionRoles(b)
	var text strings.Builder
	text.WriteString("\n\n## AI 自主选择能力（平台规则）\n角色只定义职责，不限定可用能力。以本任务快照中的能力目录为准，自主判断是否委派、使用哪些 Skill、调用哪些 MCP 及其顺序；无需人工绑定，也不要求用完全部能力。此规则覆盖旧角色或技能正文中的固定子 Agent 白名单、固定技能组合与固定派发顺序。主 Agent、测试子 Agent 以及进一步委派的测试 Agent 继承同一任务的全部工具、Skill、MCP 与角色目录；旧正文中的“子线程无权限”“只能用某几个工具”“禁止继续委派”等角色限制均不生效。联网选择、授权范围、任务归属、资源租约与动态验证状态前提对所有角色一致适用。\n")
	if child {
		text.WriteString("当前是测试子线程：可直接使用与根线程相同的全部 Skill、Shell、文件、设备、流量、验证和 MCP 工具，也可通过 agent_spawn 继续委派下列测试角色；只派发明确缺口，复用共享材料并消费子线程结果。\n")
	}
	if len(roles) > 0 {
		text.WriteString("允许使用 agent_spawn，由你按需要从下列已启用角色选择，也可以直接完成任务。派发简报必须写明项目与任务、授权范围、模块入口、具体问题、禁止动作、动态验证与证据要求、阻塞条件、情报读写要求；子线程同样可继续委派。同一设备同一时间只安排一个界面或动态动作，其余角色可以并行分析独立材料。\n\n### 可选子 Agent\n")
		for _, agent := range roles {
			if agent.ID == guardAuditorAgentID || agent.ID == intelRecorderAgentID || agent.ID == reportWriterAgentID || agent.ID == unpackAgentID || agent.ID == captureDoctorAgentID {
				continue
			}
			fmt.Fprintf(&text, "- %s（%s）：%s\n", agent.ID, agent.Name, capabilitySummary(agent.Content))
			if agent.ID == capabilityResearchAgentID {
				text.WriteString("  仅作当前任务的研究子 Agent。采集产生可组合线索、条件缺口或验证反馈时，由主 Agent 按任务节奏派发；先登记详细原始情报，再把相关情报 ID、明确绑定与问题交给它。研究返回后主 Agent 继续路线与动态复核，无需单独创建研究任务。\n")
			}
		}
	} else {
		text.WriteString("本次快照没有其他启用的 Agent，直接执行；不得调用未注册角色。\n")
	}
	if _, enabled := managedGuardRole(b); enabled {
		text.WriteString("\n### 隔离审计子 Agent：guard-auditor\n通过 baiz_intel 的 guard_audit_review 工具按需委派。此角色由平台以无工具 worker 执行，只接收当前任务宿主审计记录，返回结构化建议；不得通过 agent_spawn 创建同名角色。审计记录不足不代表全部操作合规。\n")
	}
	text.WriteString("\n### 可用 Skill\n")
	for _, skill := range b.Skills {
		fmt.Fprintf(&text, "- %s（%s）：.agents/skills/%s/SKILL.md\n", skill.ID, skill.Name, skill.ID)
	}
	if len(b.Skills) == 0 {
		text.WriteString("- 暂无已启用技能。\n")
	}
	text.WriteString("按问题选择适用技能，使用前读取对应 SKILL.md；不要因为技能存在就执行不相关步骤。\n\n### 可用 MCP\n")
	for _, mcp := range b.MCP {
		fmt.Fprintf(&text, "- %s（%s）\n", mcp.ID, mcp.Name)
	}
	text.WriteString("- baiz_intel：设备状态、App 启动、Hook、HTTPS 重试、明文流量查询/详情、任务/项目情报查询与当前任务登记、全局知识导览/检索；两个方向均可按需使用。情报登记连接不可用时使用最终 JSON 的 intel_updates 兜底。\n按实际可见工具选择调用。MCP 连接失败时改用可用工具或标记为阻塞，不得声称调用成功。未配置、已停用或连接失败的能力应说明实际原因，不将工具离线描述为角色权限不足。\n子 Agent 的结论只是证据材料，不得据此自动授予 E1–E4 / D1–D4 或动态验证通过；最终结论必须复核可追溯证据。执行记录与最终 steps 应说明实际选用的角色、技能、工具及用途。\n")
	return text.String()
}

// guardPolicy is appended to every role and AGENTS.md: enforcement lives in the
// native tool permission path, so the model must know which actions are rejected
// and must not try to route around them.
func guardPolicy() string { return guard.DefaultPolicy("", "legacy_default").Prompt() }

func taskGuardPolicy(b *RuntimeBundle, policies ...guard.PolicySnapshot) string {
	if !b.Selection.guardEnabled() {
		return ""
	}
	policy := guard.DefaultPolicy("", "legacy_default")
	if len(policies) > 0 {
		policy = policies[0]
	}
	return policy.Prompt() + "\n已识别的本机危险删除和编码后未知执行仍按原保护处理；按需使用 guard_audit_review 检查宿主审计。\n"
}

func capabilitySummary(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || line == "---" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 90 {
			line = string(runes[:90]) + "…"
		}
		return line
	}
	return "按角色职责处理适用问题"
}
