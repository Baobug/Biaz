package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"baiz/internal/device"
	"baiz/internal/localtime"
	"baiz/internal/reportdoc"
)

type reportObservation struct{ ID, Kind, At, Text string }
type reportFigure struct {
	ID, Path, Caption, SHA256 string
	SourcePath                string
	Data                      []byte `json:"-"`
}
type reportFinding struct {
	ID, Title, Severity, Description string
	Analysis                         FindingAnalysis
	EvidenceIDs                      []string
	Observations                     []reportObservation
	Figures                          []reportFigure
}
type reportBrief struct {
	ID, Title, Severity, Impact string
	EvidenceIDs                 []string
}
type reportPending struct {
	ID, Title, Status, Detail string
	EvidenceIDs               []string
	Observations              []reportObservation `json:"observations,omitempty"`
}
type reportSensitive struct{ ID, Name, Type, Value, Source, Impact, Verification string }
type reportFacts struct {
	EvidenceArchives map[string]string      `json:"evidence_archives,omitempty"`
	TaskID           string                 `json:"task_id"`
	GoalHash         string                 `json:"goal_hash"`
	Name             string                 `json:"name"`
	Status           string                 `json:"status"`
	Device           string                 `json:"device"`
	Apps             []TaskSampleIdentity   `json:"apps"`
	Profile          *reportProfile         `json:"profile,omitempty"`
	TestDevice       *device.Device         `json:"test_device,omitempty"`
	Detailed         []reportFinding        `json:"detailed_verified_high"`
	Brief            []reportBrief          `json:"other_verified"`
	Sensitive        []reportSensitive      `json:"high_impact_sensitive"`
	Pending          []reportPending        `json:"pending_candidates,omitempty"`
	Rejected         []reportRejected       `json:"verified_not_reproduced,omitempty"`
	GoalGaps         []GoalCriterion        `json:"goal_gaps,omitempty"`
	HasGoalCriteria  bool                   `json:"has_goal_criteria,omitempty"`
	CaptureCoverage  *reportCaptureCoverage `json:"capture_coverage,omitempty"`
	Warnings         []string               `json:"warnings,omitempty"`
}

func reportVerified(t Task, f Finding) bool {
	return f.Verdict == "verified_dynamic" && findingDynamicStatus(t, f) == "verified"
}
func highReportSeverity(severity string) bool { return severity == "high" || severity == "critical" }
func sourceTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	})
}

func initialReportFacts(t Task) (reportFacts, map[string]bool) {
	profile := reportTaskProfile(t)
	facts := reportFacts{TaskID: t.ID, GoalHash: taskGoalHash(t), Name: t.Name, Status: t.Status, Device: t.DeviceSerial, Apps: append([]TaskSampleIdentity(nil), t.SampleIdentities...), Profile: &profile, TestDevice: reportStoredDevice(t), Detailed: []reportFinding{}, Brief: []reportBrief{}, Sensitive: []reportSensitive{}, Rejected: reportRejectedPaths(t)}
	if review := t.GoalReview; review != nil && (review.GoalHash == "" || review.GoalHash == facts.GoalHash) {
		facts.HasGoalCriteria = len(review.Criteria) > 0
		for _, criterion := range review.Criteria {
			if criterion.Status == "gap" || criterion.Status == "blocked" {
				facts.GoalGaps = append(facts.GoalGaps, criterion)
			}
		}
	}
	contributing := map[string]bool{}
	recorded := map[string]bool{}
	for _, evidence := range t.Evidence {
		if evidence.Kind != "simulation" {
			recorded[evidence.ID] = true
		}
	}
	for _, f := range t.Findings {
		if !reportVerified(t, f) {
			continue
		}
		if strings.Contains(f.Acceptance, "legacy_keywords") {
			facts.Warnings = append(facts.Warnings, "历史关键词升格结果待按新规则复核："+f.ID+"（"+f.Title+"）；保留原结论和证据。")
		}
		contributing[f.ID] = true
		for _, token := range sourceTokens(f.Acceptance) {
			contributing[token] = true
		}
		impact := f.Description
		if f.Analysis != nil && f.Analysis.Impact != "" {
			impact = f.Analysis.Impact
		}
		var hostRefs []string
		for _, ref := range f.DynamicValidation.EvidenceIDs {
			if recorded[ref] && !slices.Contains(hostRefs, ref) {
				hostRefs = append(hostRefs, ref)
			}
		}
		if !highReportSeverity(f.Severity) {
			facts.Brief = append(facts.Brief, reportBrief{f.ID, f.Title, f.Severity, impact, hostRefs})
			continue
		}
		finding := reportFinding{ID: f.ID, Title: f.Title, Severity: f.Severity, Description: f.Description, EvidenceIDs: append(hostRefs, f.EvidenceIDs...), Observations: []reportObservation{}, Figures: []reportFigure{}}
		if f.Analysis != nil {
			finding.Analysis = *f.Analysis
		}
		if f.DynamicValidation != nil {
			finding.EvidenceIDs = append(finding.EvidenceIDs, f.DynamicValidation.EvidenceIDs...)
		}
		if t.Validation != nil {
			for _, c := range t.Validation.Candidates {
				if slices.Contains(sourceTokens(f.Acceptance), c.FindingID) {
					contributing[c.SourceID] = true
					finding.EvidenceIDs = append(finding.EvidenceIDs, c.EvidenceIDs...)
				}
			}
		}
		seen := map[string]bool{}
		refs := []string{}
		for _, ref := range finding.EvidenceIDs {
			if ref != "" && !seen[ref] {
				seen[ref] = true
				refs = append(refs, ref)
			}
		}
		finding.EvidenceIDs = refs
		facts.Detailed = append(facts.Detailed, finding)
	}
	sort.SliceStable(facts.Detailed, func(i, j int) bool {
		if facts.Detailed[i].Severity != facts.Detailed[j].Severity {
			return facts.Detailed[i].Severity == "critical"
		}
		return facts.Detailed[i].ID < facts.Detailed[j].ID
	})
	sort.SliceStable(facts.Brief, func(i, j int) bool { return facts.Brief[i].ID < facts.Brief[j].ID })
	return facts, contributing
}

func reportSummaryFacts(tx *sql.Tx, t Task) (reportFacts, map[string]bool, error) {
	facts, contributing := initialReportFacts(t)
	var err error
	facts.Pending, err = reconcileReportPending(tx, t, contributing)
	if err == nil {
		facts.CaptureCoverage, err = reportDeviceCaptureCoverage(tx, t)
	}
	return facts, contributing, err
}

func (rt *RuntimeIntegration) collectReportFacts(t Task, root string, contexts ...context.Context) (reportFacts, error) {
	ctx := context.Background()
	if len(contexts) > 0 {
		ctx = contexts[0]
	}
	var facts reportFacts
	var contributing map[string]bool
	var intelligence []Intelligence
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		facts, contributing, err = reportSummaryFacts(tx, t)
		if err != nil {
			return err
		}
		intelligence, err = rt.store.scopedIntelRecords(tx, t.ProjectID, t.ID)
		return err
	})
	if err != nil {
		return facts, err
	}
	rt.enrichReportApps(ctx, facts.Apps)
	// A task that never stored a snapshot gets one read of the current inventory.
	if facts.TestDevice == nil {
		facts.TestDevice = rt.lookupReportDevice(ctx, t.DeviceSerial)
	}
	for _, item := range intelligence {
		if !reportSensitiveEligible(item, contributing) {
			continue
		}
		impact, verification := "权限范围及实际危害需依据已登记证据核对", "敏感材料观察；不单独授予漏洞结论"
		if item.Details != nil && item.Details.ValueReason != "" {
			impact = item.Details.ValueReason
		}
		if contributing[item.ID] {
			verification = "关联本任务已确认高危影响"
		}
		facts.Sensitive = append(facts.Sensitive, reportSensitive{item.ID, item.Name, item.Type, item.Value, item.Source, impact, verification})
	}
	for i := range facts.Detailed {
		finding := &facts.Detailed[i]
		runs := map[string]bool{}
		direct := map[string]bool{}
		err = rt.store.transaction(func(tx *sql.Tx) error {
			for _, ref := range finding.EvidenceIDs {
				for _, e := range t.Evidence {
					if e.ID == ref {
						finding.Observations = append(finding.Observations, reportObservation{ref, e.Kind, e.CreatedAt, e.Content})
					}
				}
				for _, c := range t.Commands {
					if c.ID == ref || c.ItemID == ref {
						runs[c.RunID] = true
						finding.Observations = append(finding.Observations, reportObservation{ref, "command", c.CreatedAt, c.Command + "\n" + truncateText(c.Output, 8000)})
					}
				}
				if e, eErr := get[ProbeEvent](tx, "probe_event", ref); eErr == nil && e.TaskID == t.ID && e.ProjectID == t.ProjectID {
					runs[e.RunID] = true
					finding.Observations = append(finding.Observations, reportObservation{ref, e.Kind, e.CreatedAt, e.Data})
				}
				if a, aErr := get[uiAction](tx, "device_ui_action", ref); aErr == nil && a.TaskID == t.ID && a.ProjectID == t.ProjectID {
					runs[a.RunID] = true
					direct[a.BeforeID] = true
					direct[a.AfterID] = true
				}
				if s, sErr := get[uiObservation](tx, "device_ui_snapshot", ref); sErr == nil && s.TaskID == t.ID && s.ProjectID == t.ProjectID {
					direct[s.ID] = true
					runs[s.RunID] = true
				}
				var run string
				_ = tx.QueryRow("SELECT run_id FROM traffic WHERE id=? AND task_id=? AND project_id=?", ref, t.ID, t.ProjectID).Scan(&run)
				if run != "" {
					runs[run] = true
				}
			}
			return nil
		})
		if err != nil {
			return facts, err
		}
		for _, ref := range finding.EvidenceIDs {
			if d, e := rt.store.trafficDetail(t.ProjectID, t.ID, ref); e == nil && d.PayloadKind == "http_plaintext" && d.State == "completed" {
				finding.Observations = append(finding.Observations, reportObservation{ref, "http_plaintext", d.StartedAt, reportPacket(d, true) + "\n" + reportPacket(d, false)})
			}
		}
		var snapshots []uiObservation
		err = rt.store.transaction(func(tx *sql.Tx) error {
			rows, e := tx.Query("SELECT body FROM records WHERE kind='device_ui_snapshot' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.project_id')=? ORDER BY json_extract(body,'$.created_at') DESC", t.ID, t.ProjectID)
			if e != nil {
				return e
			}
			defer rows.Close()
			for rows.Next() {
				var raw []byte
				if e = rows.Scan(&raw); e != nil {
					return e
				}
				var s uiObservation
				if e = json.Unmarshal(raw, &s); e != nil {
					return e
				}
				if s.ImagePath != "" && (direct[s.ID] || runs[s.RunID]) {
					snapshots = append(snapshots, s)
				}
			}
			return rows.Err()
		})
		if err != nil {
			return facts, err
		}
		sort.SliceStable(snapshots, func(i, j int) bool { return direct[snapshots[i].ID] && !direct[snapshots[j].ID] })
		for _, s := range snapshots {
			if len(finding.Figures) >= 4 {
				break
			}
			raw, e := readReportAsset(root, s.ImagePath, 8<<20, s.ImageSHA256)
			if e != nil {
				facts.Warnings = append(facts.Warnings, "截图不可核验："+s.ID)
				continue
			}
			_, format, e := image.DecodeConfig(bytes.NewReader(raw))
			if e != nil || format != "png" && format != "jpeg" {
				facts.Warnings = append(facts.Warnings, "截图格式不可用："+s.ID)
				continue
			}
			sum := sha256.Sum256(raw)
			ext := ".png"
			if format == "jpeg" {
				ext = ".jpg"
			}
			path := filepath.ToSlash(filepath.Join("screenshots", hex.EncodeToString(sum[:16])+ext))
			caption := "直接引用的界面证据"
			if !direct[s.ID] {
				caption = "关联运行上下文截图，不单独证明漏洞影响"
			}
			caption += " · " + localtime.Display(s.CreatedAt) + " · " + s.ID
			finding.Figures = append(finding.Figures, reportFigure{ID: s.ID, Path: path, Caption: caption, SHA256: hex.EncodeToString(sum[:]), SourcePath: s.ImagePath, Data: raw})
		}
	}
	for i := range facts.Pending {
		facts.Pending[i].Observations = rt.pendingObservations(t, facts.Pending[i].EvidenceIDs)
	}
	if err = rt.store.restoreArchivedReportFacts(t, root, &facts); err != nil {
		return facts, err
	}
	sort.SliceStable(facts.Sensitive, func(i, j int) bool { return facts.Sensitive[i].ID < facts.Sensitive[j].ID })
	return facts, nil
}

func reportSensitiveEligible(item Intelligence, confirmed map[string]bool) bool {
	if strings.TrimSpace(item.Value) == "" {
		return false
	}
	if item.Details != nil && (item.Details.ValueLevel == "none" || item.Details.ValueLevel == "low") {
		return false
	}
	meta := strings.ToLower(item.Name + " " + item.Asset + " " + item.Notes)
	if item.Details != nil {
		meta += " " + strings.ToLower(item.Details.Purpose+" "+item.Details.ValueReason+" "+item.Details.Limitations)
	}
	local := strings.Contains(meta, "本地") && (strings.Contains(meta, "加密") || strings.Contains(meta, "解密") || strings.Contains(meta, "aes") || strings.Contains(meta, "rsa") || strings.Contains(meta, "sm4"))
	for _, term := range []string{"local encryption", "local crypto", "客户端加解密", "local aes", "local rsa", "local sm4"} {
		local = local || strings.Contains(meta, term)
	}
	if local {
		return false
	}
	if item.Type == "aksk" {
		return true
	}
	if confirmed[item.ID] && secretType(item.Type) {
		return true
	}
	return false
}

func readReportAsset(root, path string, limit int64, expected string) ([]byte, error) {
	// Evidence references use slash-separated paths in stored records on every host.
	path = filepath.FromSlash(path)
	if filepath.IsAbs(path) || filepath.Clean(path) != path || !safeReportAssetPath(path) {
		return nil, bad("报告证据路径不属于任务目录")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	current := ""
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if part == "" || strings.HasPrefix(part, ".") {
			return nil, bad("报告证据路径包含隐藏目录或穿越")
		}
		current = filepath.Join(current, part)
		info, e := r.Lstat(current)
		if e != nil {
			return nil, e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, bad("报告证据不能是符号链接")
		}
	}
	f, err := r.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, bad("报告证据文件超出预算")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, bad("报告证据文件超出预算")
	}
	if expected != "" {
		sum := sha256.Sum256(raw)
		if !strings.EqualFold(expected, hex.EncodeToString(sum[:])) {
			return nil, bad("报告证据摘要已改变")
		}
	}
	return raw, nil
}
func safeReportAssetPath(path string) bool {
	for _, prefix := range []string{"artifacts", "evidence", "captures", "result"} {
		if strings.HasPrefix(path, prefix+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// reportNarrative is the writer's prose. Summary and Cause belong to the
// retired contract; they are still decoded so a stored session replays.
type reportNarrative struct {
	Summary    string                     `json:"summary,omitempty"`
	Findings   []reportFindingNarrative   `json:"findings"`
	Candidates []reportCandidateNarrative `json:"candidates,omitempty"`
}
type reportFindingNarrative struct {
	ID           string      `json:"finding_id"`
	Trigger      string      `json:"trigger,omitempty"`
	Introduction string      `json:"introduction"`
	Cause        string      `json:"cause,omitempty"`
	Audit        string      `json:"audit,omitempty"`
	Reproduction string      `json:"reproduction"`
	Impact       string      `json:"impact"`
	Remediation  string      `json:"remediation"`
	EvidenceIDs  []string    `json:"evidence_ids"`
	POCs         []reportPOC `json:"pocs,omitempty"`
}

// reportCandidateNarrative explains one host candidate that was not confirmed.
type reportCandidateNarrative struct {
	ID       string `json:"candidate_id"`
	Impact   string `json:"impact"`
	Evidence string `json:"evidence"`
	Reason   string `json:"reason"`
	Missing  string `json:"missing"`
}
type reportPOC struct {
	File        string   `json:"file"`
	Title       string   `json:"title,omitempty"`
	Usage       string   `json:"usage"`
	Content     string   `json:"content"`
	EvidenceIDs []string `json:"evidence_ids"`
}

func reportNarrativeFinding(n reportNarrative, id string) reportFindingNarrative {
	for _, value := range n.Findings {
		if value.ID == id {
			return value
		}
	}
	return reportFindingNarrative{}
}

func reportNarrativeCandidate(n reportNarrative, id string) reportCandidateNarrative {
	for _, value := range n.Candidates {
		if value.ID == id {
			return value
		}
	}
	return reportCandidateNarrative{}
}

func reportSeverityName(value string) string {
	switch value {
	case "critical":
		return "严重"
	case "high":
		return "高危"
	case "medium":
		return "中危"
	case "low":
		return "低危"
	case "info":
		return "提示"
	default:
		return "未分级"
	}
}

// Derive the opening conclusion from the same stored rows as the report body.
// A free-form writer summary cannot override these counts on export or replay.
func reportSummaryText(facts reportFacts) string {
	severityCounts := map[string]int{}
	for _, f := range facts.Detailed {
		severityCounts[reportSeverityName(f.Severity)]++
	}
	for _, f := range facts.Brief {
		severityCounts[reportSeverityName(f.Severity)]++
	}
	var levels []string
	for _, label := range []string{"严重", "高危", "中危", "低危", "提示", "未分级"} {
		if count := severityCounts[label]; count > 0 {
			levels = append(levels, fmt.Sprintf("%s %d 项", label, count))
		}
	}
	confirmed := fmt.Sprintf("本任务已确认漏洞 %d 项", len(facts.Detailed)+len(facts.Brief))
	if len(levels) > 0 {
		confirmed += "（" + strings.Join(levels, "、") + "）"
	}
	blocked, withEvidence := 0, 0
	for _, c := range facts.Pending {
		if c.Status == "blocked" {
			blocked++
		} else if len(c.EvidenceIDs) > 0 {
			withEvidence++
		}
	}
	coverage := "本任务尚无当前目标的逐项验收记录。"
	if facts.HasGoalCriteria {
		coverage = fmt.Sprintf("未满足的验收条目 %d 项。", len(facts.GoalGaps))
	}
	return fmt.Sprintf("%s。待确认候选 %d 项（其中已关联证据 %d 项），受阻候选 %d 项。%s", confirmed, len(facts.Pending)-blocked, withEvidence, blocked, coverage)
}

func reportSummaryBlocks(facts reportFacts) []reportdoc.Block {
	blocks := []reportdoc.Block{{Kind: "paragraph", Text: reportSummaryText(facts)}}
	if facts.CaptureCoverage != nil {
		blocks = append(blocks, reportdoc.Block{Kind: "paragraph", Text: facts.CaptureCoverage.summary()})
	}
	rows := [][]string{{"发现或检查项", "状态", "观察与依据"}}
	for _, f := range facts.Detailed {
		impact := f.Analysis.Impact
		if impact == "" {
			impact = f.Description
		}
		rows = append(rows, []string{f.Title, "已确认 · " + reportSeverityName(f.Severity), reportSummaryDetail(impact, f.EvidenceIDs)})
	}
	for _, f := range facts.Brief {
		rows = append(rows, []string{f.Title, "已确认 · " + reportSeverityName(f.Severity), reportSummaryDetail(f.Impact, f.EvidenceIDs)})
	}
	for _, c := range facts.Pending {
		status := "待确认 · " + validationStatusLabel(c.Status)
		if c.Status == "blocked" {
			status = "受阻"
		}
		rows = append(rows, []string{c.Title, status, reportSummaryDetail(c.Detail, c.EvidenceIDs)})
	}
	for _, criterion := range facts.GoalGaps {
		status := "验收待补证"
		if criterion.Status == "blocked" {
			status = "验收受阻"
		}
		rows = append(rows, []string{criterion.Requirement, status, reportSummaryDetail(criterion.Detail, criterion.EvidenceIDs)})
	}
	if len(rows) > 1 {
		blocks = append(blocks, reportdoc.Block{Kind: "table", Rows: rows})
	}
	return blocks
}

func reportSummaryDetail(detail string, refs []string) string {
	text := strings.TrimSpace(detail)
	if preview := truncateText(text, 360); preview != text {
		text = preview + "…"
	}
	if len(refs) > 0 {
		text = strings.TrimSpace(text + " 证据 " + refs[0])
	}
	return text
}

// Traffic packets are already wrapped in host-generated Markdown fences. A
// document code block needs their contents, not another visible fence layer.
// Match each exact outer fence so literal backticks inside a body survive.
func reportPacketPlain(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	fence := ""
	out := []string{}
	for _, line := range lines {
		if fence != "" && line == fence {
			fence = ""
			continue
		}
		if fence == "" && strings.HasSuffix(line, "http") {
			candidate := strings.TrimSuffix(line, "http")
			if len(candidate) >= 3 && strings.Trim(candidate, "`") == "" {
				fence = candidate
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
