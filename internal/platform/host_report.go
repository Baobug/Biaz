package platform

import (
	"baiz/internal/localtime"
	"baiz/internal/reportdoc"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type FindingAnalysis struct {
	Cause       string `json:"cause"`
	Impact      string `json:"impact"`
	Remediation string `json:"remediation"`
}

func validFindingAnalysis(a *FindingAnalysis) bool {
	return a == nil || len(a.Cause) <= 8000 && len(a.Impact) <= 8000 && len(a.Remediation) <= 8000
}
func (rt *RuntimeIntegration) handleReportAnalysis(w http.ResponseWriter, r *http.Request) {
	s := rt.requestIntelSession(w, r)
	if s == nil {
		return
	}
	var in struct {
		RequestID       string `json:"request_id"`
		ExpectedVersion *int   `json:"expected_version"`
		FindingID       string `json:"finding_id"`
		ClaimID         string `json:"claim_id,omitempty"`
		Cause           string `json:"cause"`
		Impact          string `json:"impact"`
		Remediation     string `json:"remediation"`
	}
	if !jsonBody(w, r, &in) {
		return
	}
	a := FindingAnalysis{Cause: in.Cause, Impact: in.Impact, Remediation: in.Remediation}
	if !validFindingAnalysis(&a) {
		respond(w, 400, nil, bad("分析每项最多8000字节"))
		return
	}
	var task Task
	var board BlackboardEntry
	rt.blackboardMu.Lock()
	defer rt.blackboardMu.Unlock()
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		task, err = liveWorkTask(tx, s)
		if err != nil {
			return err
		}
		index := -1
		for i, f := range task.Findings {
			if f.ID == in.FindingID {
				index = i
				break
			}
		}
		if index < 0 {
			return errNotFound
		}
		raw, _ := json.Marshal(a)
		board, err = putBoardTx(tx, task, s, blackboardInput{RequestID: in.RequestID, Key: "analysis/" + in.FindingID, ExpectedVersion: in.ExpectedVersion, ClaimID: in.ClaimID, Kind: "decision", Status: "resolved", Title: "报告分析 · " + task.Findings[index].Title, Body: string(raw)}, false)
		if err != nil {
			return err
		}
		task.Findings[index].Analysis = &a
		return save(tx, "task", task.ID, task)
	})
	if err == nil {
		_ = rt.mirrorBlackboard(task)
	}
	respond(w, 200, map[string]any{"id": board.ID, "version": board.Version, "status": "analysis_saved"}, err)
}

func hostEvidenceText(t Task, refs []string, packets map[string]string, root string) string {
	var b strings.Builder
	for _, ref := range refs {
		if path, ok := packets[ref]; ok {
			fmt.Fprintf(&b, "\n- 实际流量 `%s`：完整请求/响应见 `%s`。\n", ref, filepath.Join(root, path))
			continue
		}
		for _, c := range t.Commands {
			if c.ID == ref {
				code := "未记录"
				if c.ExitCode != nil {
					code = fmt.Sprint(*c.ExitCode)
				}
				fmt.Fprintf(&b, "\n- 命令观察 `%s`，退出状态 `%s`；执行时间 `%s`。\n", c.ID, code, localtime.Display(c.CreatedAt))
				b.WriteString(packetFence(c.Command, "sh"))
				fmt.Fprintf(&b, "输出预览（完整记录见 command-observations.json）：\n%s", packetFence(truncateText(c.Output, 1200), "text"))
			}
		}
		for _, e := range t.Evidence {
			if e.ID == ref {
				fmt.Fprintf(&b, "\n- 宿主证据 `%s`：%s。\n", e.ID, strings.ReplaceAll(e.Title, "\n", " "))
			}
		}
	}
	if b.Len() == 0 {
		if len(refs) == 0 {
			b.WriteString("本项暂无执行观察引用。\n")
		} else {
			fmt.Fprintf(&b, "本项原始记录引用 %s；详情请见对应的宿主记录。\n", strings.Join(refs, "、"))
		}
	}
	return b.String()
}
func hostFindingSection(t Task, f Finding, packets map[string]string, root string) string {
	analysis := f.Analysis
	if analysis == nil {
		analysis = &FindingAnalysis{}
	}
	text := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return "尚无经证据支持的分析，待补充。"
		}
		return v
	}
	intro := "本项保留为原始登记，动态核验记录状态为 `" + findingDynamicStatus(t, f) + "`。"
	if reportVerified(t, f) {
		intro = "宿主动态确认，原始证据见下文。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n### %s\n\n#### 1. 漏洞标题\n\n%s\n\n#### 2. 简介\n\n宿主登记：`%s`，方向 `%s`，判定 `%s`，来源严重度 `%s`。%s\n", f.ID, strings.ReplaceAll(f.Title, "\n", " "), f.ID, f.Module, f.Verdict, f.Severity, intro)
	if strings.TrimSpace(f.Acceptance) != "" {
		fmt.Fprintf(&b, "\n宿主登记来源：%s。\n", strings.ReplaceAll(f.Acceptance, "\n", " "))
	}
	fmt.Fprintf(&b, "\n#### 3. 成因\n\n%s\n\n#### 4. POC\n\n以下仅拼装实际执行记录；预期/基线未记录时不得补猜。\n", text(analysis.Cause))
	refs := append([]string{}, f.EvidenceIDs...)
	if f.DynamicValidation != nil {
		for _, ref := range f.DynamicValidation.EvidenceIDs {
			if !slices.Contains(refs, ref) {
				refs = append(refs, ref)
			}
		}
	}
	for _, a := range t.ValidationAttempts {
		if a.FindingID == f.ID {
			fmt.Fprintf(&b, "\n验证尝试 `%s`：`%s`。实际记录：%s\n", a.ID, a.Status, a.Detail)
			refs = append(refs, a.EvidenceIDs...)
		}
	}
	b.WriteString(hostEvidenceText(t, refs, packets, root))
	fmt.Fprintf(&b, "\n#### 5. 危害\n\n%s\n\n宿主保存的原始判定标记为 `%s`，本次核验状态见简介。\n\n#### 6. 修复方法\n\n%s\n\n#### 7. 数据包\n", text(analysis.Impact), f.Verdict, text(analysis.Remediation))
	found := false
	for _, ref := range refs {
		if path, ok := packets[ref]; ok {
			fmt.Fprintf(&b, "\n- `%s` · `%s`（宿主从本任务捕获记录还原）。\n", ref, filepath.Join(root, path))
			found = true
		}
	}
	if !found {
		b.WriteString("\n无本候选关联的完整HTTP捕获记录；不手抄或伪造报文。\n")
	}
	return b.String()
}

func (rt *RuntimeIntegration) assembleProgressHostReport(taskID, runID string, secrets *secretSet) error {
	t, err := rt.store.Task(taskID)
	if err != nil {
		return err
	}
	if t.Mode != "native" || t.Status != "completed" && t.Status != "needs_evidence" && t.Status != "blocked" && t.Status != "waiting_user" {
		return nil
	}
	closure := closedWithoutAcceptance(t) && t.GoalReview.RunID == runID
	if closure && slices.ContainsFunc(t.ReportFiles, func(f TaskReportFile) bool { return f.RunID == runID && f.Kind == "closure" }) {
		return nil
	}
	root, err := rt.store.taskDirectory(t)
	if err != nil {
		return err
	}
	base := filepath.Join("artifacts", "host-reports", runID)
	if _, err = workspaceDir(root, base); err != nil {
		return err
	}
	var facts reportFacts
	if err := rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		facts, _, err = reportSummaryFacts(tx, t)
		return err
	}); err != nil {
		return err
	}
	packets := map[string]string{}
	refs := map[string]bool{}
	for _, r := range t.ReportTraffic {
		refs[r.ID] = true
	}
	for _, a := range t.ValidationAttempts {
		for _, ref := range a.EvidenceIDs {
			refs[ref] = true
		}
	}
	for _, pending := range facts.Pending {
		for _, ref := range pending.EvidenceIDs {
			refs[ref] = true
		}
	}
	for ref := range refs {
		if !safeStorageID(ref) {
			continue
		}
		d, e := rt.store.trafficDetail(t.ProjectID, t.ID, ref)
		if e != nil || d.PayloadKind != "http_plaintext" || d.State != "completed" {
			continue
		}
		path := filepath.Join(base, "packets", ref+".md")
		body := "# 实际捕获报文 " + ref + "\n\n" + reportPacket(d, true) + "\n" + reportPacket(d, false)
		if e = workspaceWrite(root, path, []byte(body)); e != nil {
			return e
		}
		packets[ref] = path
	}
	commands, _ := json.MarshalIndent(t.Commands, "", "  ")
	if err = workspaceWrite(root, filepath.Join(base, "command-observations.json"), commands); err != nil {
		return err
	}
	var b strings.Builder
	b.Write(reportdoc.Markdown(reportdoc.Document{
		Title:    strings.ReplaceAll(t.Name, "\n", " "),
		Subtitle: fmt.Sprintf("宿主进度报告 · 任务 %s · 状态 %s · 生成时间 %s", t.ID, t.Status, localtime.Display(now())),
		Blocks:   reportSummaryBlocks(facts),
	}))
	b.WriteString("## 目标信息\n")
	b.WriteString(taskReportFacts(t))
	if closure {
		fmt.Fprintf(&b, "\n## 收尾与验收缺口\n\n%s\n", t.GoalReview.Summary)
	}
	for _, s := range t.SampleIdentities {
		fmt.Fprintf(&b, "\n样本文件：`%s`；包名 `%s`；版本 `%s` (`%s`)；SHA256 `%s`。\n", s.SampleID, s.Package, s.VersionName, s.VersionCode, s.SHA256)
	}
	b.WriteString("\n## 宿主登记详情\n")
	for _, f := range t.Findings {
		section := hostFindingSection(t, f, packets, root)
		path := filepath.Join(base, "findings", f.ID+".md")
		if err = workspaceWrite(root, path, []byte(section)); err != nil {
			return err
		}
		if b.Len()+len(section) < 512<<10 {
			b.WriteString(section)
		} else {
			fmt.Fprintf(&b, "\n- 完整七段分析 `%s`：`%s`。\n", f.ID, filepath.Join(root, path))
		}
	}
	if len(facts.Pending) > 0 {
		b.WriteString("\n### 待确认问题与测试缺口\n")
		for _, pending := range facts.Pending {
			fmt.Fprintf(&b, "\n- `%s` · %s · %s\n\n%s\n", pending.ID, strings.ReplaceAll(pending.Title, "\n", " "), validationStatusLabel(pending.Status), pending.Detail)
			if len(pending.EvidenceIDs) > 0 {
				fmt.Fprintf(&b, "\n证据引用 %s\n", strings.Join(pending.EvidenceIDs, "、"))
				b.WriteString(hostEvidenceText(t, pending.EvidenceIDs, packets, root))
			}
		}
	}
	if t.Validation != nil {
		listedNegative := false
		for _, candidate := range t.Validation.Candidates {
			if candidate.Status != "not_reproduced" {
				continue
			}
			if !listedNegative {
				b.WriteString("\n### 已记录的未复现结果\n")
				listedNegative = true
			}
			fmt.Fprintf(&b, "\n- `%s` · %s · %s\n", candidate.FindingID, strings.ReplaceAll(candidate.Title, "\n", " "), candidate.Detail)
			if len(candidate.EvidenceIDs) > 0 {
				b.WriteString(hostEvidenceText(t, candidate.EvidenceIDs, packets, root))
			}
		}
	}
	b.WriteString("\n## 敏感信息泄露\n\n下列仅为本任务敏感材料元数据；原文保存在加密情报中。持有固定材料不等于已证明生产泄露，未关联影响闭环的条目保持待核实。\n")
	err = rt.store.transaction(func(tx *sql.Tx) error {
		rows, e := tx.Query(`SELECT id,coalesce(json_extract(body,'$.name'),''),coalesce(json_extract(body,'$.type'),''),coalesce(json_extract(body,'$.details.discovery_location'),''),coalesce(json_extract(body,'$.details.limitations'),'') FROM intelligence WHERE json_extract(body,'$.task_id')=? AND json_extract(body,'$.project_id')=? AND length(ciphertext)>0 ORDER BY rowid LIMIT 128`, t.ID, t.ProjectID)
		if e != nil {
			return e
		}
		defer rows.Close()
		count := 0
		for rows.Next() {
			var id, name, kind, location, limitation string
			if e = rows.Scan(&id, &name, &kind, &location, &limitation); e != nil {
				return e
			}
			fmt.Fprintf(&b, "\n- `%s` · %s · 类型 `%s`；来源：%s；限制：%s。原文不展开。\n", id, truncateText(name, 200), kind, truncateText(location, 400), truncateText(limitation, 400))
			count++
		}
		if count == 0 {
			b.WriteString("\n没有本任务已登记的加密敏感材料，未作泄露结论。\n")
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	reportPath := filepath.Join(base, "report.md")
	manifestPath := filepath.Join(base, "files.tsv")
	if err = workspaceWrite(root, reportPath, []byte("# 宿主报告拼装中\n")); err != nil {
		return err
	}
	if err = workspaceWrite(root, manifestPath, []byte("absolute_path\tpurpose\n")); err != nil {
		return err
	}
	b.WriteString("\n## 产出文件清单\n\n完整清单由宿主遍历当前任务的实际 artifacts/evidence/captures 文件生成，一行一个完整路径；符号链接与私有运行时目录不列入。\n")
	fmt.Fprintf(&b, "\n- 正式报告：`%s`\n- 完整文件清单：`%s`\n- 命令原文：`%s`\n", filepath.Join(root, reportPath), filepath.Join(root, manifestPath), filepath.Join(root, base, "command-observations.json"))
	for _, p := range packets {
		fmt.Fprintf(&b, "- 实际数据包：`%s`\n", filepath.Join(root, p))
	}
	for _, p := range t.ReportFiles {
		fmt.Fprintf(&b, "- 原始分析材料：`%s`\n", filepath.Join(root, p.Path))
	}
	raw := []byte(b.String())
	if len(raw) > maxReportBytes {
		return fmt.Errorf("宿主报告超出2MiB索引预算；已保留逐项文件和完整清单")
	}
	if err = workspaceWrite(root, reportPath, raw); err != nil {
		return err
	}
	hash := sha256.Sum256(raw)
	key := "reportfile_host_" + hex.EncodeToString(hash[:12])
	snapshotPath := filepath.Join("artifacts", "report-files", key+".md")
	if err = workspaceWrite(root, snapshotPath, raw); err != nil {
		return err
	}
	if err = writeHostFileManifest(root, manifestPath); err != nil {
		return err
	}
	return rt.store.transaction(func(tx *sql.Tx) error {
		current, e := get[Task](tx, "task", t.ID)
		if e != nil {
			return e
		}
		if current.Status != t.Status {
			return nil
		}
		for _, f := range current.ReportFiles {
			if f.ID == key || closure && f.RunID == runID && f.Kind == "closure" {
				return nil
			}
		}
		if len(current.ReportFiles) >= 32 && !(closure && len(current.ReportFiles) == 32) {
			return bad("报告索引已达32份，宿主完整文件仍保留")
		}
		title, kind := "宿主拼装正式报告", "analysis"
		if closure {
			title, kind = "执行收尾报告（验收未满足）", "closure"
		}
		current.ReportFiles = append(current.ReportFiles, TaskReportFile{ID: key, Module: "host", RunID: runID, Title: title, Kind: kind, Path: snapshotPath, SourcePath: reportPath, SHA256: hex.EncodeToString(hash[:]), Bytes: len(raw), Status: "host_assembled", CreatedAt: now(), Partial: current.Status != "completed"})
		current.Report = string(raw)
		markDeliveredReport(&current)
		event(&current, "host_report", "宿主已按结构化事实拼装报告，原始模型材料保留待复核")
		return save(tx, "task", current.ID, current)
	})
}
func writeHostFileManifest(root, path string) error {
	if _, err := workspaceDir(root, filepath.Dir(path)); err != nil {
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	tmp := path + "." + id("manifest")
	f, err := r.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	defer r.Remove(tmp)
	if _, err = fmt.Fprintln(f, "absolute_path\tpurpose"); err != nil {
		return err
	}
	count := 0
	for _, dir := range []string{"artifacts", "evidence", "captures"} {
		err = filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, e error) error {
			if os.IsNotExist(e) {
				return nil
			}
			if e != nil {
				return e
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if p == filepath.Join(root, tmp) {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			count++
			if count > 1000000 {
				return fmt.Errorf("文件清单超过100万项，未声称完整")
			}
			_, e = fmt.Fprintf(f, "%s\t%s\n", p, dir)
			return e
		})
		if err != nil {
			return err
		}
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return r.Rename(tmp, path)
}
