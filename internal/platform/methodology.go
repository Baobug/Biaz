package platform

import "strings"

type AuditPolicy struct {
	Source            string   `json:"source"`
	ClientFocus       []string `json:"client_focus"`
	BackendFocus      []string `json:"backend_focus"`
	Chain             []string `json:"chain"`
	ClientAcceptance  string   `json:"client_acceptance"`
	BackendAcceptance string   `json:"backend_acceptance"`
}

func auditPolicy() AuditPolicy {
	return AuditPolicy{Source: "双方向渗透方法论.md · 2026-10-19", ClientFocus: []string{"本地信任边界", "凭证泄露与自有账号身份验证", "私有数据影响", "App UID 代码执行候选"}, BackendFocus: []string{"身份→接口→对象→数据", "认证与对象授权", "输入解析", "基础设施与供应链"}, Chain: []string{"E1 投递可达", "E2 边界突破", "E3 到达 Sink", "E4 影响闭环"}, ClientAcceptance: taskClientAcceptance, BackendAcceptance: "只读优先，测试账号、单条记录和最小证明；保留请求/响应差分，第三方身份与云服务单独登记授权。不批量取数、不横向、不持久化。"}
}

func decorateFinding(f *Finding) {
	f.Gates = []EvidenceGate{{ID: "E1", Title: "投递/入口", Status: "simulated", Detail: "仅合成入口，未在生产环境投递"}, {ID: "E2", Title: "边界", Status: "simulated", Detail: "合成状态差异，不是实际绕过"}, {ID: "E3", Title: "到达能力点", Status: "simulated", Detail: "合成观察，需要真实代码与运行证据"}, {ID: "E4", Title: "影响闭环", Status: "unverified", Detail: "未取得生产环境 harm token"}}
	f.Category = "authorization_candidate"
	f.Acceptance = auditPolicy().BackendAcceptance
	if f.Module == "reverse" {
		f.Category = "client_local_candidate"
		f.Title = "合成本地资源信任边界候选（非 RCE 证明）"
		f.Acceptance = auditPolicy().ClientAcceptance
	}
}

func methodologyReport(t Task) string {
	policy := auditPolicy()
	if t.Methodology != nil {
		policy = *t.Methodology
	}
	var b strings.Builder
	label := "当前仅模拟执行，不把候选当作真实漏洞。"
	if t.Mode == "native" {
		label = "BaizAgent 执行记录需人工复核，不把模型候选当作已确认漏洞。"
	}
	b.WriteString("\n## 双方向方法论与证据完整度\n\n来源：" + policy.Source + "。" + label + "\n\n")
	for _, module := range selectedModules(t) {
		if module == "reverse" {
			b.WriteString("### 客户端本地与凭证方向\n\n重点：" + strings.Join(policy.ClientFocus, "、") + "。\n\n" + policy.ClientAcceptance + "\n\n动态加载需分别证明写原语、路径映射、消费点、执行上下文和完整性五闸，缺项保留假设。\n\n")
		} else {
			b.WriteString("### App 服务端方向\n\n重点：" + strings.Join(policy.BackendFocus, "、") + "。\n\n" + policy.BackendAcceptance + "\n\n")
		}
	}
	b.WriteString("触发成本：零点击/一键/多步/MITM 按实际条件登记，不把调试工具赋予的效果算作应用漏洞。生产可迁移性单列为已验证或未验证；仅当任务目标明确要求生产复验时，缺少该项才构成验收缺口。\n\n")
	for _, f := range t.Findings {
		b.WriteString("#### " + f.Title + "\n\n")
		if len(f.Gates) == 0 {
			b.WriteString("历史记录未登记 E1–E4，保留原始结论，不补造证据。\n\n")
		}
		for _, g := range f.Gates {
			b.WriteString("- " + g.ID + " " + g.Title + "：" + g.Status + "；" + g.Detail + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}
