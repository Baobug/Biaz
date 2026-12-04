package platform

import (
	"fmt"
	"slices"
	"strings"

	"baiz/internal/localtime"
	"baiz/internal/reportdoc"
)

// Table widths are twips for the text column of the exported Word page.
var (
	reportInfoWidths      = []int{1800, 6506}
	reportFindingWidths   = []int{700, 2400, 700, 1500, 3006}
	reportRejectedWidths  = []int{2800, 5506}
	reportBriefWidths     = []int{700, 2600, 800, 4206}
	reportCandidateWidths = []int{700, 2700, 1300, 3606}
	reportGapWidths       = []int{3000, 1100, 4206}
)

// The disclaimer is fixed text. The tool's author neither runs nor reviews a
// test, so nothing the writer returns may reword it.
var reportDisclaimer = []string{
	"本报告由安全测试工具 Baiz 自动生成。报告中的测试由运行该工具的使用者发起，测试目标、测试时间、测试账号和测试环境都由使用者自行选择和提供，测试过程由 AI 模型按使用者设定的目标自动执行。",
	"Baiz 的作者只提供工具本身，没有参与、授意或知晓任何一次具体的测试。使用者用本工具测什么、怎么测、测完之后如何使用和传播报告，都是使用者自己的行为，与 Baiz 作者无关。",
	"使用者应当在测试前取得目标应用所有者的明确授权，并遵守法律法规和目标方的安全测试规则。未获授权的测试所产生的一切后果，由使用者自行承担。",
	"本工具按现状提供，不作任何明示或默示的保证。AI 模型可能产生误报、漏报或不当操作，对因使用或无法使用本工具造成的任何损失，Baiz 作者不承担责任。",
	"报告内容来自测试过程中采集的证据，没有经过 Baiz 作者的审阅或确认。第四章的候补漏洞没有经过端到端验证，不构成已确认漏洞。",
	"不同意以上条款的，请不要使用本工具，也不要传播本报告。",
}

// buildReportDocument lays out the five chapters. Chapter text comes from host
// records; the writer only supplies the prose of high findings and candidates.
func buildReportDocument(facts reportFacts, narrative reportNarrative, generated string) reportdoc.Document {
	profile := reportProfile{}
	if facts.Profile != nil {
		profile = *facts.Profile
	}
	doc := reportdoc.Document{Title: reportTitle(facts, profile), Subtitle: "报告生成时间：" + localtime.Short(generated) + "（北京时间）"}
	heading := func(text string, level int) {
		doc.Blocks = append(doc.Blocks, reportdoc.Block{Kind: "heading", Text: text, Level: level})
	}
	paragraph := func(text string) {
		if text = strings.TrimSpace(text); text != "" {
			doc.Blocks = append(doc.Blocks, reportdoc.Block{Kind: "paragraph", Text: text})
		}
	}
	table := func(widths []int, rows [][]string) {
		if len(rows) > 1 {
			doc.Blocks = append(doc.Blocks, reportdoc.Block{Kind: "table", Rows: rows, Widths: widths})
		}
	}

	heading("第一章 App 信息", 1)
	table(reportInfoWidths, reportAppRows(facts, profile))
	paragraph(reportToolBoundary(profile))

	heading("第二章 已打通漏洞", 1)
	if len(facts.Detailed) == 0 {
		text := "本次测试没有已打通的高危或严重漏洞。"
		if len(facts.Brief) > 0 {
			text += fmt.Sprintf("其余已确认漏洞见 3.%d。", reportBriefSection(facts))
		}
		if len(facts.Pending) > 0 {
			text += fmt.Sprintf("另有候补漏洞 %d 项，见第四章。", len(facts.Pending))
		}
		paragraph(text)
	} else {
		paragraph(reportConfirmedIntro(facts, reportBriefSection(facts)))
		rows := [][]string{{"编号", "漏洞", "等级", "触发方式", "已证实的危害"}}
		for i, f := range facts.Detailed {
			n := reportNarrativeFinding(narrative, f.ID)
			rows = append(rows, []string{reportNumber("V", i+1), f.Title, reportSeverityName(f.Severity), reportTrigger(n, f), reportLead(reportFirst(n.Impact, f.Analysis.Impact, f.Description), 160)})
		}
		table(reportFindingWidths, rows)
	}

	heading("第三章 漏洞详情", 1)
	if len(facts.Detailed) == 0 && len(facts.Rejected) == 0 && len(facts.Brief) == 0 && len(facts.Sensitive) == 0 {
		paragraph("本次没有需要展开的已确认漏洞。")
	}
	figure := 0
	for i, f := range facts.Detailed {
		n := reportNarrativeFinding(narrative, f.ID)
		heading(fmt.Sprintf("3.%d %s %s", i+1, reportNumber("V", i+1), f.Title), 2)
		paragraph("严重度：" + reportSeverityName(f.Severity) + "。验证状态：已动态确认。")
		heading("怎么发现的", 3)
		paragraph(reportFirst(n.Introduction, f.Description))
		paragraph(reportFirst(n.Audit, n.Cause, f.Analysis.Cause))
		heading("怎么打的", 3)
		paragraph(reportFirst(n.Reproduction, "宿主材料没有提供逐步复现说明，实际执行的操作见本节原始证据。"))
		if len(n.POCs) > 0 {
			for _, poc := range n.POCs {
				text := "PoC 文件：result/poc/" + f.ID + "/" + poc.File
				if title := strings.TrimSpace(poc.Title); title != "" {
					text += "（" + title + "）"
				}
				paragraph(text)
				paragraph("用法：" + strings.TrimSpace(poc.Usage))
			}
		} else {
			paragraph("本次未生成独立 PoC 文件，复现以本节证据为准。")
		}
		heading("危害", 3)
		paragraph(reportFirst(n.Impact, f.Analysis.Impact, f.Description))
		heading("修复建议", 3)
		paragraph(reportFirst(n.Remediation, f.Analysis.Remediation, "宿主材料没有提供修复建议。"))
		heading("证据", 3)
		ids := n.EvidenceIDs
		if len(ids) == 0 {
			ids = f.EvidenceIDs
		}
		if len(ids) > 0 {
			paragraph("证据编号：" + strings.Join(ids, "、") + "。")
		}
		if len(f.Figures) == 0 && len(f.Observations) == 0 {
			paragraph("本次验证未登记可关联的截图或原始证据。")
		}
		for _, fig := range f.Figures {
			figure++
			doc.Blocks = append(doc.Blocks, reportdoc.Block{Kind: "image", Image: &reportdoc.Image{Path: fig.Path, Data: fig.Data, Caption: fmt.Sprintf("图 %d  %s（result/%s）", figure, fig.Caption, fig.Path)}})
		}
		for _, e := range f.Observations {
			if len(n.EvidenceIDs) > 0 && !slices.Contains(n.EvidenceIDs, e.ID) {
				continue
			}
			paragraph("证据 " + e.ID + " · " + e.Kind + " · " + localtime.Display(e.At))
			text := e.Text
			if e.Kind == "http_plaintext" {
				text = reportPacketPlain(text)
			}
			if len(text) > 12000 {
				text = truncateText(text, 12000) + "\n（正文预览有界；完整原文保留在宿主证据中）"
			}
			if text != "" {
				doc.Blocks = append(doc.Blocks, reportdoc.Block{Kind: "code", Text: text})
			}
		}
	}
	section := len(facts.Detailed)
	if len(facts.Rejected) > 0 {
		section++
		heading(fmt.Sprintf("3.%d 已验证未复现的路径", section), 2)
		paragraph("以下路径经过实测没有复现，列出以免重复排查。未复现只说明本次条件下没有走通，不等于已证明不存在。")
		rows := [][]string{{"路径", "验证记录"}}
		for _, r := range facts.Rejected {
			rows = append(rows, []string{r.Title, reportLead(reportFirst(r.Detail, "宿主没有留下验证记录。"), 240)})
		}
		table(reportRejectedWidths, rows)
	}
	if len(facts.Brief) > 0 {
		section++
		heading(fmt.Sprintf("3.%d 其他已确认漏洞", section), 2)
		rows := [][]string{{"编号", "漏洞", "等级", "影响面"}}
		for i, f := range facts.Brief {
			rows = append(rows, []string{reportNumber("V", len(facts.Detailed)+i+1), f.Title, reportSeverityName(f.Severity), reportLead(f.Impact, 240)})
		}
		table(reportBriefWidths, rows)
	}
	if len(facts.Sensitive) > 0 {
		section++
		heading(fmt.Sprintf("3.%d 高敏感高危害材料", section), 2)
		for _, item := range facts.Sensitive {
			name := item.Name
			if name == "" {
				name = item.Type
			}
			heading(name, 3)
			paragraph("类型：" + item.Type + "；来源：" + item.Source + "；状态：" + item.Verification)
			paragraph("影响面：" + item.Impact)
			doc.Blocks = append(doc.Blocks, reportdoc.Block{Kind: "code", Text: item.Value})
		}
	}

	heading("第四章 候补漏洞", 1)
	if len(facts.Pending) == 0 {
		paragraph("本次测试没有留下待打通的候补漏洞。")
	} else {
		paragraph(fmt.Sprintf("以下 %d 项有真实线索但本次没有打通，不构成已确认漏洞。每项写明已有证据、没打通的原因和还差什么。", len(facts.Pending)))
		rows := [][]string{{"编号", "候补", "状态", "潜在危害"}}
		for i, c := range facts.Pending {
			n := reportNarrativeCandidate(narrative, c.ID)
			rows = append(rows, []string{reportNumber("C", i+1), c.Title, reportCandidateStatus(c.Status), reportFirst(reportLead(n.Impact, 120), "本次未证实")})
		}
		table(reportCandidateWidths, rows)
		for i, c := range facts.Pending {
			n := reportNarrativeCandidate(narrative, c.ID)
			heading(fmt.Sprintf("%s %s", reportNumber("C", i+1), c.Title), 2)
			heading("已有证据", 3)
			paragraph(reportFirst(n.Evidence, reportCandidateRecord(c)))
			if n.Evidence == "" {
				for _, e := range c.Observations {
					if text := truncateText(e.Text, 2000); strings.TrimSpace(text) != "" {
						doc.Blocks = append(doc.Blocks, reportdoc.Block{Kind: "code", Text: e.ID + " · " + e.Kind + "\n" + text})
					}
				}
			}
			heading("没打通的原因", 3)
			paragraph(reportFirst(n.Reason, reportCandidateReason(c)))
			if missing := reportFirst(n.Missing, reportCandidateMissing(c)); missing != "" {
				heading("还差什么", 3)
				paragraph(missing)
			}
			if len(c.EvidenceIDs) > 0 {
				paragraph("证据引用：" + strings.Join(c.EvidenceIDs, "、"))
			}
		}
	}
	if len(facts.GoalGaps) > 0 {
		heading("未完成的验收项", 2)
		rows := [][]string{{"验收项", "状态", "说明"}}
		for _, c := range facts.GoalGaps {
			status := "待补证"
			if c.Status == "blocked" {
				status = "受阻"
			}
			note := reportLead(c.Detail, 200)
			if len(c.EvidenceIDs) > 0 {
				note = strings.TrimSpace(note + "（证据 " + strings.Join(c.EvidenceIDs, "、") + "）")
			}
			rows = append(rows, []string{c.Requirement, status, note})
		}
		table(reportGapWidths, rows)
	}
	if limitations := reportLimitations(facts); len(limitations) > 0 {
		heading("测试条件与限制", 2)
		for _, text := range limitations {
			paragraph(text)
		}
	}

	heading("第五章 免责声明", 1)
	for _, text := range reportDisclaimer {
		paragraph(text)
	}
	return doc
}

func reportNumber(prefix string, n int) string {
	return fmt.Sprintf("%s-%02d", prefix, n)
}

func reportTitle(facts reportFacts, profile reportProfile) string {
	name := facts.Name
	if len(facts.Apps) > 0 && facts.Apps[0].Error == "" {
		name = reportApplicationName(facts.Apps[0])
	}
	kind := "安全测试报告"
	switch profile.Module {
	case "客户端":
		kind = "Android 客户端安全测试报告"
	case "服务端":
		kind = "服务端安全测试报告"
	}
	return strings.TrimSpace(name + " " + kind)
}

// reportFirst returns the first value with content.
func reportFirst(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// reportLead keeps a prose field on one line for a table cell: the first line,
// cut at a sentence end when it is longer than the limit.
func reportLead(text string, limit int) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	for i := limit - 1; i > 0; i-- {
		if strings.ContainsRune("。！？；", runes[i]) {
			return strings.TrimSpace(string(runes[:i+1]))
		}
	}
	return strings.TrimSpace(string(runes[:limit])) + "…"
}

func reportAppRows(facts reportFacts, profile reportProfile) [][]string {
	var apps []TaskSampleIdentity
	for _, app := range facts.Apps {
		if app.Error == "" {
			apps = append(apps, app)
		}
	}
	each := func(pick func(TaskSampleIdentity) string) string {
		var values []string
		for _, app := range apps {
			if v := pick(app); v != "" {
				values = append(values, v)
			}
		}
		return strings.Join(values, "；")
	}
	names := each(reportApplicationName)
	if names == "" {
		names = facts.Name
	}
	rows := [][]string{{"项目", "内容"}, {"应用名称", names}}
	if len(apps) == 0 && len(facts.Apps) > 0 {
		rows = append(rows, []string{"样本", fmt.Sprintf("%d 个样本的 Manifest 身份未核验，版本不以文件名或下载记录推断", len(facts.Apps))})
	}
	for _, row := range []struct {
		label string
		value string
	}{
		{"包名", each(func(app TaskSampleIdentity) string { return app.Package })},
		{"版本", each(reportVersionText)},
		{"样本", each(reportSampleText)},
		{"SDK 版本", each(reportSDKText)},
		{"导出组件", each(reportExportText)},
		{"申请权限", each(func(app TaskSampleIdentity) string {
			if app.Permissions == 0 {
				return ""
			}
			return fmt.Sprintf("%d 项", app.Permissions)
		})},
		{"测试设备", reportDeviceText(facts)},
	} {
		if row.value != "" {
			rows = append(rows, []string{row.label, row.value})
		}
	}
	if profile.Module != "" {
		rows = append(rows, []string{"测试范围", profile.Module + reportScopeSuffix(profile.Scope)})
	}
	if profile.Account != "" {
		rows = append(rows, []string{"测试账号", profile.Account})
	}
	if period := reportPeriod(profile.StartedAt, profile.EndedAt); period != "" {
		rows = append(rows, []string{"测试时间", period})
	}
	return rows
}

func reportScopeSuffix(scope []string) string {
	if len(scope) == 0 {
		return ""
	}
	return "：" + strings.Join(scope, "、")
}

func reportVersionText(app TaskSampleIdentity) string {
	switch {
	case app.VersionName == "":
		return ""
	case app.VersionCode == "":
		return app.VersionName
	}
	return app.VersionName + "（versionCode " + app.VersionCode + "）"
}

func reportSampleText(app TaskSampleIdentity) string {
	var parts []string
	if app.Name != "" {
		parts = append(parts, app.Name)
	}
	if app.Size > 0 {
		parts = append(parts, reportSize(app.Size))
	}
	if app.SHA256 != "" {
		parts = append(parts, "SHA256 "+app.SHA256)
	}
	return strings.Join(parts, "，")
}

func reportSize(size int64) string {
	mb := float64(size) / (1 << 20)
	switch {
	case size < 1<<20:
		return fmt.Sprintf("%d KB", max(1, size>>10))
	case mb < 100:
		return fmt.Sprintf("%.1f MB", mb)
	}
	return fmt.Sprintf("%.0f MB", mb)
}

func reportSDKText(app TaskSampleIdentity) string {
	var parts []string
	if app.MinSDK > 0 {
		parts = append(parts, fmt.Sprintf("minSdk %d", app.MinSDK))
	}
	if app.TargetSDK > 0 {
		parts = append(parts, fmt.Sprintf("targetSdk %d", app.TargetSDK))
	}
	return strings.Join(parts, "，")
}

func reportExportText(app TaskSampleIdentity) string {
	var parts []string
	for _, kind := range []struct{ key, label string }{{"activity", "Activity"}, {"service", "Service"}, {"receiver", "Receiver"}, {"provider", "Provider"}} {
		count := app.Components[kind.key]
		if count.Exported == 0 {
			continue
		}
		text := fmt.Sprintf("%s %d", kind.label, count.Exported)
		if count.Default > 0 {
			text += fmt.Sprintf("（其中 %d 个因带 intent-filter 且未声明 exported 而默认导出）", count.Default)
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "，")
}

func reportDeviceText(facts reportFacts) string {
	d := facts.TestDevice
	if d == nil {
		if facts.Device == "" {
			return ""
		}
		return facts.Device + "（未保存设备信息快照）"
	}
	var parts []string
	if d.Model != "" {
		parts = append(parts, d.Model)
	}
	if d.DeviceName != "" && d.DeviceName != d.Model {
		parts = append(parts, "（"+d.DeviceName+"）")
	}
	if d.AndroidVersion != "" {
		text := "Android " + d.AndroidVersion
		if d.SDKLevel != "" {
			text += "（SDK " + d.SDKLevel + "）"
		}
		parts = append(parts, text)
	}
	if d.ABI != "" {
		parts = append(parts, d.ABI)
	}
	if d.Emulator {
		parts = append(parts, "模拟器")
	}
	if d.RootStatus == "root" {
		parts = append(parts, "已 Root")
	}
	if len(parts) == 0 {
		return d.Serial
	}
	return strings.Join(parts, "，")
}

func reportPeriod(start, end string) string {
	from, to := localtime.Short(start), localtime.Short(end)
	if from == "" {
		return ""
	}
	if to == "" || to == from {
		return from + "（北京时间）"
	}
	return from + " 至 " + to + "（北京时间）"
}

// reportToolBoundary states what the host observed in use. It does not infer
// what a tool was used for; the reproduction steps and evidence carry that.
func reportToolBoundary(profile reportProfile) string {
	env := profile.Environment
	var parts []string
	if len(env.Tools) > 0 {
		parts = append(parts, "本次测试观察到的工具："+strings.Join(env.Tools, "、")+"。")
	}
	if env.Frida != "" {
		parts = append(parts, "测试期间 "+env.Frida+" 连接过测试设备。")
	}
	if env.Traffic {
		text := fmt.Sprintf("流量采集已开启，共捕获 %d 个数据包", env.Packets)
		if env.HTTPS != "" {
			text += "，HTTPS 解密：" + env.HTTPS
		}
		parts = append(parts, text+"。")
	}
	if env.UIActions > 0 {
		parts = append(parts, fmt.Sprintf("界面操作 %d 次。", env.UIActions))
	}
	if len(parts) == 0 {
		return ""
	}
	if len(env.Roles) > 0 {
		parts = append(parts, "参与的 Agent 角色："+strings.Join(env.Roles, "、")+"。")
	}
	if len(env.Skills) > 0 {
		parts = append(parts, "载入的技能："+strings.Join(env.Skills, "、")+"。")
	}
	return strings.Join(parts, "") + fmt.Sprintf("以上是宿主登记的实际使用情况（命令 %d 条）；各工具在具体漏洞复现中的作用以第三章的复现步骤和证据为准。", env.Commands)
}

// reportBriefSection is the number of the section listing confirmed findings
// that are not high or critical, or 0 when the report has none.
func reportBriefSection(facts reportFacts) int {
	if len(facts.Brief) == 0 {
		return 0
	}
	return len(facts.Detailed) + min(1, len(facts.Rejected)) + 1
}

func reportConfirmedIntro(facts reportFacts, other int) string {
	counts := map[string]int{}
	for _, f := range facts.Detailed {
		counts[reportSeverityName(f.Severity)]++
	}
	for _, f := range facts.Brief {
		counts[reportSeverityName(f.Severity)]++
	}
	var levels []string
	for _, label := range []string{"严重", "高危", "中危", "低危", "提示", "未分级"} {
		if counts[label] > 0 {
			levels = append(levels, fmt.Sprintf("%s %d 项", label, counts[label]))
		}
	}
	text := fmt.Sprintf("本次测试共确认漏洞 %d 项（%s）。", len(facts.Detailed)+len(facts.Brief), strings.Join(levels, "、"))
	if len(facts.Brief) > 0 {
		text += fmt.Sprintf("高危和严重 %d 项见下表，其余 %d 项见 3.%d。", len(facts.Detailed), len(facts.Brief), other)
	}
	if len(facts.Pending) > 0 {
		text += fmt.Sprintf("另有候补漏洞 %d 项，有真实线索但本次没有打通，见第四章。", len(facts.Pending))
	}
	return text
}

func reportTrigger(n reportFindingNarrative, f reportFinding) string {
	// A stored session predates the trigger field; the opening sentence of its
	// introduction is the closest description of how the finding is reached.
	if text := reportLead(n.Trigger, maxReportTrigger); text != "" {
		return text
	}
	return reportLead(reportFirst(n.Introduction, f.Description), maxReportTrigger)
}

func reportCandidateStatus(status string) string {
	switch status {
	case "blocked":
		return "受阻"
	case "reproduced":
		return "局部复现，待确认"
	case "needs_evidence":
		return "待补证"
	case "pending":
		return "待验证"
	}
	return validationStatusLabel(status)
}

func reportCandidateRecord(c reportPending) string {
	if c.Detail == "" {
		return "宿主没有登记文字验证记录，线索见下方原始证据。"
	}
	return "宿主验证记录：" + c.Detail
}

func reportCandidateReason(c reportPending) string {
	var lead string
	switch c.Status {
	case "blocked":
		lead = "动态验证受阻，没有走通复现步骤。"
	case "reproduced":
		lead = "只复现了局部现象，危害或归属尚未闭环，不能确认为漏洞。"
	case "needs_evidence":
		lead = "现有证据不足以确认实际危害。"
	case "unverified":
		lead = "尚未进行动态验证。"
	default:
		lead = "动态验证未完成。"
	}
	if c.Detail == "" {
		return lead
	}
	return lead + "宿主验证记录：" + c.Detail
}

func reportCandidateMissing(c reportPending) string {
	switch c.Status {
	case "blocked":
		return "解除上述阻碍后重跑验证。"
	case "reproduced":
		return "补齐身份归属或实际危害的证据。"
	}
	return "按验收项完成动态验证并留存证据。"
}

func reportLimitations(facts reportFacts) []string {
	var out []string
	if facts.CaptureCoverage != nil {
		out = append(out, facts.CaptureCoverage.summary())
	}
	for _, warning := range facts.Warnings {
		out = append(out, "注意："+warning)
	}
	return out
}
