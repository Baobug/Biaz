package guard

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const PolicySchemaVersion = 1
const PolicyRuleset = "server-effects-v1"

type ServerRules struct {
	BlockedMethods      []string `json:"blocked_methods"`
	BlockDestructiveSQL bool     `json:"block_destructive_sql"`
	BlockBulkTransfer   bool     `json:"block_bulk_transfer"`
	BlockMassProbing    bool     `json:"block_mass_probing"`
	BlockServiceDamage  bool     `json:"block_service_damage"`
}

// A task owns an immutable snapshot once execution has been admitted. The same
// values drive the executable checks, model instructions and audit attribution.
type PolicySnapshot struct {
	Ruleset       string      `json:"ruleset"`
	SchemaVersion int         `json:"schema_version"`
	TaskID        string      `json:"task_id"`
	Revision      int         `json:"revision"`
	Source        string      `json:"source"`
	Focus         string      `json:"focus"`
	Server        ServerRules `json:"server"`
	Digest        string      `json:"digest"`
}

func DefaultPolicy(taskID, source string) PolicySnapshot {
	p := PolicySnapshot{Ruleset: PolicyRuleset, SchemaVersion: PolicySchemaVersion, TaskID: taskID, Revision: 1, Source: source, Focus: "server", Server: ServerRules{BlockedMethods: []string{"DELETE", "PATCH", "PUT"}, BlockDestructiveSQL: true, BlockBulkTransfer: true, BlockMassProbing: true, BlockServiceDamage: true}}
	p.Seal()
	return p
}

func (p *PolicySnapshot) Seal() {
	methods := append([]string{}, p.Server.BlockedMethods...)
	for i := range methods {
		methods[i] = strings.ToUpper(strings.TrimSpace(methods[i]))
	}
	sort.Strings(methods)
	p.Server.BlockedMethods = methods
	p.Digest = ""
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	p.Digest = hex.EncodeToString(sum[:])
}

func (p PolicySnapshot) Validate(taskID string) error {
	if p.Ruleset != PolicyRuleset || p.SchemaVersion != PolicySchemaVersion || p.TaskID != taskID || p.Revision < 1 || p.Focus != "server" {
		return fmt.Errorf("任务护栏策略版本或归属无效")
	}
	if p.Source != "system_default" && p.Source != "legacy_default" && p.Source != "user" {
		return fmt.Errorf("任务护栏策略来源无效")
	}
	seen := map[string]bool{}
	for _, method := range p.Server.BlockedMethods {
		if method == "" || len(method) > 20 || seen[method] {
			return fmt.Errorf("禁止方法为空或重复")
		}
		for _, ch := range method {
			if ch < 'A' || ch > 'Z' {
				return fmt.Errorf("HTTP 方法格式无效")
			}
		}
		seen[method] = true
	}
	expected := p.Digest
	p.Seal()
	if expected == "" || expected != p.Digest {
		return fmt.Errorf("任务护栏策略摘要不匹配")
	}
	return nil
}

func (p PolicySnapshot) BlocksMethod(method string) bool {
	for _, blocked := range p.Server.BlockedMethods {
		if strings.EqualFold(strings.TrimSpace(method), blocked) {
			return true
		}
	}
	return false
}

func (p PolicySnapshot) ShortPrompt() string {
	return fmt.Sprintf("红线标准：服务端护栏 policy.v%d，来源=%s，摘要=%s；禁止 HTTP 方法=%s；破坏性SQL=%t、批量传输=%t、大规模探测=%t、服务破坏=%t（true为禁止）。设备准备与本机产出遵循其绑定/路径校验，生产影响结论另行验收。", p.Revision, p.Source, p.Digest, strings.Join(p.Server.BlockedMethods, ","), p.Server.BlockDestructiveSQL, p.Server.BlockBulkTransfer, p.Server.BlockMassProbing, p.Server.BlockServiceDamage)
}

func (p PolicySnapshot) CompactPrompt() string {
	digest := p.Digest
	if len(digest) > 16 {
		digest = digest[:16]
	}
	return fmt.Sprintf("服务端红线标准v%d[%s]：禁方法=%s；禁SQL/传输/探测/服务=%t/%t/%t/%t。", p.Revision, digest, strings.Join(p.Server.BlockedMethods, ","), p.Server.BlockDestructiveSQL, p.Server.BlockBulkTransfer, p.Server.BlockMassProbing, p.Server.BlockServiceDamage)
}

func (p PolicySnapshot) Prompt() string {
	return "## 服务端护栏与审批（任务红线标准·宿主策略快照）\n" + p.ShortPrompt() + "\n" +
		"本策略主要约束对服务端的主动测试，包括客户端分析阶段发起的服务端请求；普通本机读写、报告/复现脚本的正文、授权设备安装与Root/Hook准备不按服务端命令判断。所有工具与Skills继续对主、子Agent开放，执行前统一校验。\n" +
		"只在本任务授权内做最小证明，真实用户数据不扩大采集；POST和GET也不能仅凭方法名称推断安全，含删除/修改语义的接口需核实。设备正常业务操作和被动采集仍由原设备/包名/会话边界管理；不得利用它们规避明确禁止的服务端主动操作。\n" +
		"生产无ADB/Root的影响结论与实验室研究条件分别说明；实验室Root不等于生产可利用。任务文件在结束后保留，临时线程、探针和设备租约照常关闭。本策略不提供操作系统或网络沙箱。\n" +
		"平台拒绝返回origin=platform_guard和not_executed，不是目标WAF或业务响应，不能作为漏洞或防护证据；不得通过编码、脚本、换工具或子Agent绕过。按可继续的最小验证路线执行，缺少事实先补上下文。\n"
}
