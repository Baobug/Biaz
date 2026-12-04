package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"baiz/internal/agent"
	"baiz/internal/device"
	"baiz/internal/reportdoc"
)

func TestReportIntroducesVerifiedAppNameAndPutsImpactBeforeRawEvidence(t *testing.T) {
	facts := reportFacts{Name: "111", Apps: []TaskSampleIdentity{{APKIdentity: device.APKIdentity{AppName: "测试 App", Package: "com.fixture.app", VersionName: "1.2.3"}}}, Detailed: []reportFinding{{ID: "f", Title: "已确认影响", Severity: "high", Observations: []reportObservation{{ID: "proof", Text: "raw original proof"}}}}}
	narrative := reportNarrative{Findings: []reportFindingNarrative{{ID: "f", Trigger: "打开测试入口", Introduction: "触发条件", Impact: "可读取自有测试对象", Remediation: "校验对象归属", EvidenceIDs: []string{"proof"}}}}
	raw := string(reportdoc.Markdown(buildReportDocument(facts, narrative, now())))
	for _, want := range []string{"# 测试 App 安全测试报告", "报告生成时间：", "（北京时间）", "| 应用名称 | 测试 App |", "| 包名 | com.fixture.app |", "| 版本 | 1.2.3 |"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing %q in report: %s", want, raw)
		}
	}
	if strings.Index(raw, "可读取自有测试对象") > strings.Index(raw, "raw original proof") {
		t.Fatal("raw protocol obscures the impact")
	}
}

func TestReportKeepsUnconfirmedCandidatesOutOfConfirmedChapters(t *testing.T) {
	rt, task, root := reportFixture(t)
	task.Validation = &ValidationStage{Candidates: []ValidationCandidate{
		{FindingID: "pending-a", Title: "疑似凭证泄露", Status: "reproduced", Detail: "身份归属待核实", EvidenceIDs: []string{"probe-a"}},
		{FindingID: "blocked-b", Title: "身份核对", Status: "blocked", Detail: "测试身份服务不可用"},
		{FindingID: "negative-c", Title: "已排除的路径", Status: "not_reproduced"},
	}}
	facts, err := rt.collectReportFacts(task, root)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(reportdoc.Markdown(buildReportDocument(facts, reportNarrative{}, now())))
	confirmed, candidates, ok := strings.Cut(raw, "## 第四章 候补漏洞")
	if !ok {
		t.Fatal(raw)
	}
	for _, want := range []string{"C-01 疑似凭证泄露", "身份归属待核实", "probe-a", "测试身份服务不可用", "不构成已确认漏洞"} {
		if !strings.Contains(candidates, want) {
			t.Fatalf("missing %q in candidates: %s", want, candidates)
		}
	}
	for _, unwanted := range []string{"疑似凭证泄露", "身份归属待核实", "probe-a", "测试身份服务不可用"} {
		if strings.Contains(confirmed, unwanted) {
			t.Fatal("candidate leaked into confirmed chapters", unwanted)
		}
	}
	if !strings.Contains(confirmed, "3.2 已验证未复现的路径") || !strings.Contains(confirmed, "已排除的路径") {
		t.Fatal("tested-negative path is not listed in chapter 3")
	}
	if strings.Contains(candidates, "已排除的路径") {
		t.Fatal("negative candidate included among pending items", candidates)
	}
}

func TestReportMarksExplicitLegacyKeywordPromotion(t *testing.T) {
	rt, task, root := reportFixture(t)
	task.Findings[0].Acceptance = "定级依据：旧review关键词回退（legacy_keywords）"
	facts, err := rt.collectReportFacts(task, root)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(reportdoc.Markdown(buildReportDocument(facts, reportNarrative{}, now())))
	if !strings.Contains(raw, "历史关键词升格结果待按新规则复核") || !strings.Contains(raw, task.Findings[0].ID) {
		t.Fatal(raw)
	}
}

func TestReportRendersSelectedOriginalEvidenceWithoutDumpingEveryBaseline(t *testing.T) {
	facts := reportFacts{Name: "fixture", Detailed: []reportFinding{{ID: "high", Title: "已确认影响", Observations: []reportObservation{{ID: "core", Kind: "page_request", Text: "exact-original-value"}, {ID: "baseline", Kind: "jsapi_callback", Text: "unrelated-baseline-list"}}}}}
	narrative := reportNarrative{Findings: []reportFindingNarrative{{ID: "high", EvidenceIDs: []string{"core"}}}}
	raw := string(reportdoc.Markdown(buildReportDocument(facts, narrative, now())))
	if !strings.Contains(raw, "exact-original-value") || strings.Contains(raw, "unrelated-baseline-list") {
		t.Fatal("evidence selection not respected")
	}
}

func TestReportPacketRenderingUnwrapsOnlyHostFences(t *testing.T) {
	input := "````http\nPOST /fixture HTTP/1.1\r\n\r\n```\nexact-original-body\n````\n正文：捕获完整"
	text := reportPacketPlain(input)
	if strings.Contains(text, "````http") || strings.Contains(text, "\r") || !strings.Contains(text, "\n```\nexact-original-body\n") || !strings.Contains(text, "捕获完整") {
		t.Fatal(text)
	}
}

func reportFixture(t *testing.T) (*RuntimeIntegration, Task, string) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s)
	t.Cleanup(rt.Close)
	_, err := EnsureRuntimeDefaults(s, Toolchain{}, false)
	if err != nil {
		t.Fatal(err)
	}
	task.Status = "completed"
	task.Mode = "native"
	task.Evidence = []Evidence{{ID: "proof-high", Kind: "host_confirmed", Content: "合成宿主原始观察", CreatedAt: now()}, {ID: "proof-low", Kind: "command", Content: "低危详细内容不应展开", CreatedAt: now()}}
	for _, x := range []struct{ id, severity, verdict, proof string }{{"high", "high", "verified_dynamic", "proof-high"}, {"low", "low", "verified_dynamic", "proof-low"}, {"unverified", "critical", "unverified", "proof-high"}, {"blocked", "high", "verified_dynamic", "proof-high"}} {
		v := &DynamicValidation{Status: "verified", Detail: "合成验证已完成", EvidenceIDs: []string{x.proof}}
		if x.id == "blocked" {
			v.Status = "blocked"
		}
		task.Findings = append(task.Findings, Finding{ID: x.id, Title: x.id + "发现", Severity: x.severity, Verdict: x.verdict, Description: x.id + "简介", EvidenceIDs: []string{x.proof}, DynamicValidation: v, Analysis: &FindingAnalysis{Cause: x.id + "详细成因", Impact: x.id + "影响面", Remediation: x.id + "修复建议"}})
	}
	root, err := s.taskDirectory(task)
	if err != nil {
		t.Fatal(err)
	}
	var pngData bytes.Buffer
	_ = png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 80, 120)))
	sum := sha256.Sum256(pngData.Bytes())
	_ = workspaceWrite(root, "artifacts/ui/one.png", pngData.Bytes())
	snapshot := uiObservation{ID: "ui_snapshot-report", TaskID: task.ID, ProjectID: task.ProjectID, RunID: "run-proof", ImagePath: "artifacts/ui/one.png", ImageSHA256: hex.EncodeToString(sum[:]), CreatedAt: now()}
	task.Findings[0].EvidenceIDs = append(task.Findings[0].EvidenceIDs, snapshot.ID)
	if err = s.transaction(func(tx *sql.Tx) error {
		if e := save(tx, "device_ui_snapshot", snapshot.ID, snapshot); e != nil {
			return e
		}
		return save(tx, "task", task.ID, task)
	}); err != nil {
		t.Fatal(err)
	}
	for _, x := range []IntelInput{{Type: "aksk", Name: "合成云凭证", Value: "synthetic-access-key-and-secret", Source: "fixture"}, {Type: "secret", Name: "本地 AES 加解密密钥", Value: "LOCAL-KEY-EXCLUDED", Source: "fixture"}, {Type: "note", Name: "普通情报", Value: "INTELLIGENCE-EXCLUDED", Source: "fixture"}} {
		x.ProjectID, x.TaskID = task.ProjectID, task.ID
		if _, err = s.CreateIntelRecord(x); err != nil {
			t.Fatal(err)
		}
	}
	return rt, task, root
}

// validReportOutput is what the writer returns for reportFixture: prose for
// the single dynamically verified high finding and no PoC.
func validReportOutput() string {
	return `{"findings":[{"finding_id":"high","trigger":"点击一条测试链接","introduction":"已记录的高危影响","audit":"从入口到问题点的代码位置与数据流","reproduction":"依据宿主原始记录复核测试步骤","impact":"high影响面","remediation":"收紧边界检查","evidence_ids":["proof-high"]}]}`
}
func validReportCandidate(id string) string {
	return `{"candidate_id":"` + id + `","impact":"成立时可读取他人数据","evidence":"观察到差异 proof-a","reason":"缺身份对照","missing":"补双账号对照"}`
}

func TestFinalReportAgentSelectionExportsAndIdempotency(t *testing.T) {
	rt, task, root := reportFixture(t)
	before, _ := json.Marshal(task.Findings)
	calls := 0
	rt.reporterRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		if spec.RoleID != reportWriterAgentID || spec.NoTools || spec.ThreadID == "" || spec.TaskID != task.ID || spec.Concurrency < 1 || cb.Approve == nil {
			t.Fatal("report worker did not inherit runtime", spec.RoleID)
		}
		return validReportOutput(), nil
	}
	if err := rt.assembleHostReport(task.ID, "run-final", newSecretSet()); err != nil {
		t.Fatal(err)
	}
	current, _ := rt.store.Task(task.ID)
	if calls != 1 || current.ReportGeneration == nil || current.ReportGeneration.Status != "completed" || len(current.ReportFiles) != 2 {
		t.Fatalf("worker %d job %+v", calls, current.ReportGeneration)
	}
	for _, s := range []string{"high发现", "high影响面", "low发现", "low影响面", "synthetic-access-key-and-secret", "screenshots/"} {
		if !strings.Contains(current.Report, s) {
			t.Fatal("missing", s)
		}
	}
	for _, s := range []string{"low详细成因", "low修复建议", "unverified发现", "blocked发现", "LOCAL-KEY-EXCLUDED", "INTELLIGENCE-EXCLUDED"} {
		if strings.Contains(current.Report, s) {
			t.Fatal("unexpected detail", s)
		}
	}
	after, _ := json.Marshal(current.Findings)
	if !bytes.Equal(before, after) || current.Status != "completed" {
		t.Fatal("report changed authoritative verdicts")
	}
	mux := http.NewServeMux()
	rt.store.registerReportFiles(mux)
	for _, f := range current.ReportFiles {
		if !strings.HasPrefix(f.Path, "result/") {
			t.Fatal(f.Path)
		}
		w := call(mux, "GET", "/api/tasks/"+task.ID+"/report-files/"+f.ID+"?download=1", "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if f.Format == "docx" {
			if !strings.Contains(w.Header().Get("Content-Type"), "wordprocessingml") {
				t.Fatal(w.Header())
			}
			if _, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len())); err != nil {
				t.Fatal(err)
			}
		}
	}
	if dir := os.Getenv("BAIZ2_REPORT_QA_DIR"); dir != "" {
		if raw, e := json.Marshal(current); e == nil {
			if e := workspaceWrite(dir, filepath.Join("pipeline", "task.json"), raw); e != nil {
				t.Fatal(e)
			}
		}
		tx, e := rt.store.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
		if e != nil {
			t.Fatal(e)
		}
		facts, _, e := reportSummaryFacts(tx, current)
		tx.Rollback()
		if e != nil {
			t.Fatal(e)
		}
		summary, e := json.Marshal(map[string]any{"task_id": task.ID, "markdown": string(reportSummaryMarkdown(facts)), "matches_published": false})
		if e != nil {
			t.Fatal(e)
		}
		if e := workspaceWrite(dir, filepath.Join("pipeline", "summary.json"), summary); e != nil {
			t.Fatal(e)
		}
		for _, f := range current.ReportFiles {
			raw, _ := os.ReadFile(filepath.Join(root, f.Path))
			if e := workspaceWrite(dir, filepath.Join("pipeline", filepath.Base(f.Path)), raw); e != nil {
				t.Fatal(e)
			}
		}
		for _, asset := range current.ReportGeneration.Assets {
			raw, _ := os.ReadFile(filepath.Join(root, asset.Path))
			if e := workspaceWrite(dir, filepath.Join("pipeline", strings.TrimPrefix(asset.Path, "result/")), raw); e != nil {
				t.Fatal(e)
			}
		}
	}
	asset := current.ReportGeneration.Assets[0]
	url := "/api/tasks/" + task.ID + "/result-assets/" + filepath.Base(asset.Path)
	if w := call(mux, "GET", url, ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := call(mux, "GET", "/api/tasks/"+task.ID+"/result-assets/unknown.png", ""); w.Code != 404 {
		t.Fatal("unindexed asset", w.Code)
	}
	if err := rt.assembleHostReport(task.ID, "run-final", newSecretSet()); err != nil || calls != 1 {
		t.Fatal("non-idempotent", calls, err)
	}
	_ = workspaceWrite(root, asset.Path, []byte("changed"))
	if w := call(mux, "GET", url, ""); w.Code != 409 {
		t.Fatal("modified screenshot served", w.Code)
	}
	if err := rt.assembleHostReport(task.ID, "run-final", newSecretSet()); err != nil || calls != 2 {
		t.Fatal("damaged export not repaired", calls, err)
	}
	current, _ = rt.store.Task(task.ID)
	if len(current.ReportFiles) != 2 {
		t.Fatal("final indexes grow", len(current.ReportFiles))
	}
}

func TestReportWorkerFailureCancellationAndRestart(t *testing.T) {
	rt, task, _ := reportFixture(t)
	rt.reporterRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return "", fmt.Errorf("synthetic model failure")
	}
	if err := rt.assembleHostReport(task.ID, "run-final", nil); err != nil {
		t.Fatal(err)
	}
	current, _ := rt.store.Task(task.ID)
	if current.ReportGeneration.Status != "fallback" || !strings.Contains(current.ReportGeneration.Error, "synthetic model failure") || !strings.Contains(current.Report, "high详细成因") {
		t.Fatal(current.ReportGeneration)
	}
	mutateTask(t, rt.store, task.ID, func(t *Task) { t.Findings[0].Analysis.Cause = "changed cause" })
	rt.reporterRun = func(ctx context.Context, s agent.Spec, c agent.Callbacks) (string, error) {
		return "", context.Canceled
	}
	// The runner's cancellation is visible as a worker failure, with a safe
	// host fallback. A genuinely canceled operation never publishes a new pair.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rt.assembleHostReportContext(ctx, task.ID, "cancel", nil, agent.Spec{}); err != context.Canceled {
		t.Fatal(err)
	}
	mutateTask(t, rt.store, task.ID, func(t *Task) { t.ReportGeneration.Status = "writing" })
	rt.recoverReportGeneration()
	current, _ = rt.store.Task(task.ID)
	if current.ReportGeneration.Status != "failed" || len(current.ReportGeneration.FileIDs) != 2 || current.Status != "completed" {
		t.Fatal(current.ReportGeneration)
	}
}

func TestReportNarrativeRejectsInventedVerdictOrCrossFindingEvidence(t *testing.T) {
	facts := reportFacts{Detailed: []reportFinding{{ID: "high", EvidenceIDs: []string{"proof-high"}}}, Pending: []reportPending{{ID: "pending-a"}, {ID: "pending-b"}}}
	withCandidates := func(candidates string) string {
		return strings.Replace(validReportOutput(), `"findings":[`, `"candidates":[`+candidates+`],"findings":[`, 1)
	}
	for name, text := range map[string]string{
		"foreign evidence":    strings.Replace(validReportOutput(), "proof-high", "proof-other", 1),
		"invented severity":   strings.Replace(validReportOutput(), `"audit":`, `"severity":"critical","audit":`, 1),
		"missing findings":    `{"summary":"","findings":[]}`,
		"trailing object":     validReportOutput() + "{}",
		"missing trigger":     strings.Replace(validReportOutput(), `"trigger":"点击一条测试链接",`, ``, 1),
		"multiline trigger":   strings.Replace(validReportOutput(), "点击一条测试链接", "点击一条\\n测试链接", 1),
		"unknown candidate":   withCandidates(validReportCandidate("pending-other")),
		"duplicate candidate": withCandidates(validReportCandidate("pending-a") + "," + validReportCandidate("pending-a")),
		"empty reason":        withCandidates(`{"candidate_id":"pending-b","impact":"i","evidence":"e","reason":"","missing":"m"}`),
		"multiline impact":    withCandidates(`{"candidate_id":"pending-b","impact":"i\nx","evidence":"e","reason":"r","missing":"m"}`),
	} {
		if _, err := validateReportNarrative(text, facts); err == nil {
			t.Fatal("accepted malformed report", name)
		}
	}
	for _, text := range []string{
		validReportOutput(),
		withCandidates(validReportCandidate("pending-a") + "," + validReportCandidate("pending-b")),
		// A candidate the writer left out is rendered from the host record.
		withCandidates(validReportCandidate("pending-b")),
	} {
		if _, err := validateReportNarrative(text, facts); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := validateReportNarrative("以下为报告撰写结果：\n"+validReportOutput(), facts); err != nil {
		t.Fatal("valid prefaced narrative rejected", err)
	}
}

func TestReplayReportNarrativeAcceptsLegacyStoredSession(t *testing.T) {
	facts := reportFacts{Detailed: []reportFinding{{ID: "high", EvidenceIDs: []string{"proof-high"}}}}
	legacy := `{"summary":"旧会话的开头结论","findings":[{"finding_id":"high","introduction":"旧会话的简介与触发条件","cause":"旧会话的成因","reproduction":"旧会话的复现","impact":"旧会话的影响","remediation":"旧会话的修复","evidence_ids":["proof-high"]}]}`
	if _, err := validateReportNarrative(legacy, facts); err == nil {
		t.Fatal("legacy output accepted from a live writer")
	}
	narrative, err := replayReportNarrative(legacy, facts)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(reportdoc.Markdown(buildReportDocument(facts, narrative, now())))
	for _, want := range []string{"| V-01 |", "旧会话的简介与触发条件 |", "旧会话的成因", "旧会话的复现", "本次未生成独立 PoC 文件"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing %q in replayed report: %s", want, raw)
		}
	}
	if strings.Contains(raw, "旧会话的开头结论") {
		t.Fatal("retired summary field rendered as a report conclusion")
	}
}

func TestFinalReportWriterRunsForCandidatesOnlyAndFallsBackPerCandidate(t *testing.T) {
	rt, task, _ := reportFixture(t)
	task.Validation = &ValidationStage{Candidates: []ValidationCandidate{
		{FindingID: "pending-a", Title: "疑似凭证泄露", Status: "reproduced", Detail: "身份归属待核实", EvidenceIDs: []string{"proof-high"}},
		{FindingID: "pending-b", Title: "身份核对", Status: "blocked", Detail: "测试身份服务不可用"},
	}}
	for i := range task.Findings {
		task.Findings[i].Verdict = "unverified"
		task.Findings[i].DynamicValidation = nil
	}
	if err := rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
		t.Fatal(err)
	}
	calls := 0
	rt.reporterRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		calls++
		return `{"findings":[],"candidates":[` + validReportCandidate("pending-a") + `]}`, nil
	}
	if err := rt.assembleHostReport(task.ID, "run-candidates", newSecretSet()); err != nil {
		t.Fatal(err)
	}
	current, _ := rt.store.Task(task.ID)
	if calls != 1 || current.ReportGeneration == nil || current.ReportGeneration.Status != "completed" {
		t.Fatalf("writer not run for a candidates-only task: calls=%d job=%+v", calls, current.ReportGeneration)
	}
	// high is no longer verified, so its recorded observation makes it a third candidate.
	for _, want := range []string{
		"本次测试没有已打通的高危或严重漏洞。另有候补漏洞 3 项，见第四章。",
		"### 3.1 高敏感高危害材料",
		"### C-01 疑似凭证泄露", "成立时可读取他人数据", "观察到差异 proof-a", "缺身份对照", "补双账号对照",
		"### C-02 身份核对", "宿主验证记录：测试身份服务不可用", "动态验证受阻，没有走通复现步骤。", "解除上述阻碍后重跑验证。",
		"### C-03 high发现", "尚未进行动态验证。",
	} {
		if !strings.Contains(current.Report, want) {
			t.Fatalf("missing %q in report: %s", want, current.Report)
		}
	}
	// Prose cells stay on one line; a candidate without writer prose says so.
	for _, line := range []string{"| C-01 | 疑似凭证泄露 | 局部复现，待确认 | 成立时可读取他人数据 |", "| C-02 | 身份核对 | 受阻 | 本次未证实 |"} {
		if !strings.Contains(current.Report, line) {
			t.Fatalf("missing %q in report: %s", line, current.Report)
		}
	}
	if strings.Contains(current.Report, "本次没有需要展开的已确认漏洞") {
		t.Fatal("chapter 3 denied the sensitive material it lists", current.Report)
	}
}

func TestReportSensitiveSelection(t *testing.T) {
	for _, x := range []struct {
		item         Intelligence
		linked, want bool
	}{
		{Intelligence{Type: "aksk", Value: "raw"}, false, true},
		{Intelligence{Type: "token", Value: "raw"}, false, false},
		{Intelligence{ID: "linked", Type: "token", Value: "raw"}, true, true},
		{Intelligence{ID: "linked", Type: "secret", Value: "raw", Name: "本地加解密密钥"}, true, false},
		{Intelligence{ID: "linked", Type: "secret", Value: "raw", Name: "服务端 AES key，已确认跨账号影响"}, true, true},
		{Intelligence{Type: "aksk", Value: "raw", Details: &IntelDetails{ValueLevel: "low"}}, false, false},
	} {
		if got := reportSensitiveEligible(x.item, map[string]bool{"linked": x.linked}); got != x.want {
			t.Fatalf("%+v got %v", x.item, got)
		}
	}
}

func TestReportCancellationReclaimsWorkerAndRejectsDuplicate(t *testing.T) {
	rt, task, _ := reportFixture(t)
	rt.intelURL = "http://127.0.0.1:1"
	started := make(chan struct{})
	finished := make(chan error, 1)
	rt.reporterRun = func(ctx context.Context, _ agent.Spec, _ agent.Callbacks) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { finished <- rt.assembleHostReportContext(ctx, task.ID, "cancel-test", nil, agent.Spec{}) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker not started")
	}
	if err := rt.generateFinalReport(context.Background(), task.ID, "duplicate", nil, agent.Spec{}); err == nil {
		t.Fatal("duplicate worker started")
	}
	if err := rt.store.DeleteTask(task.ID); err == nil {
		t.Fatal("task directory deleted while report worker active")
	}
	// Runtime shutdown also owns manually requested workers.
	closed := make(chan struct{})
	go func() { rt.Close(); close(closed) }()
	select {
	case err := <-finished:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("report did not cancel")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("runtime did not close")
	}
	current, _ := rt.store.Task(task.ID)
	if current.ReportGeneration.Status != "failed" || len(current.ReportFiles) != 0 || current.Status != "completed" {
		t.Fatal(current.ReportGeneration)
	}
	rt.mu.Lock()
	jobs := len(rt.reportJobs)
	rt.mu.Unlock()
	rt.intelMu.Lock()
	sessions := len(rt.intelSessions)
	rt.intelMu.Unlock()
	if jobs != 0 || sessions != 0 {
		t.Fatal("report resource leak", jobs, sessions)
	}
}

func TestReportRejectsChangedFactsAndForeignImages(t *testing.T) {
	rt, task, root := reportFixture(t)
	if err := rt.store.transaction(func(tx *sql.Tx) error {
		snapshot, e := get[uiObservation](tx, "device_ui_snapshot", "ui_snapshot-report")
		if e != nil {
			return e
		}
		snapshot.TaskID = "foreign-task"
		return save(tx, "device_ui_snapshot", snapshot.ID, snapshot)
	}); err != nil {
		t.Fatal(err)
	}
	facts, err := rt.collectReportFacts(task, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Detailed[0].Figures) != 0 {
		t.Fatal("foreign screenshot included")
	}
	writerCalls := 0
	rt.reporterRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		writerCalls++
		mutateTask(t, rt.store, task.ID, func(task *Task) { task.Findings[0].Analysis.Impact = "revised scope" })
		return validReportOutput(), nil
	}
	if err = rt.assembleHostReport(task.ID, "stale", nil); err != nil {
		t.Fatal(err)
	}
	current, _ := rt.store.Task(task.ID)
	if current.ReportGeneration.Status != "fallback" || len(current.ReportFiles) != 2 || writerCalls != 1 ||
		!strings.Contains(current.Report, "revised scope") || !strings.Contains(current.ReportGeneration.Error, "事实更新") {
		t.Fatal("failed to rebuild from current facts without another writer call", current.ReportGeneration)
	}
	outside := filepath.Join(t.TempDir(), "outside.png")
	_ = os.WriteFile(outside, []byte("private fixture"), 0600)
	_ = os.Symlink(outside, filepath.Join(root, "artifacts", "linked.png"))
	for _, path := range []string{"artifacts/../runtime-credentials.json", "artifacts/linked.png", outside, "result/../../outside.png"} {
		if _, err = readReportAsset(root, path, 1024, ""); err == nil {
			t.Fatal("unsafe asset read", path)
		}
	}
}

func TestAutomaticReportOutlivesTaskTurnWithoutHoldingScheduler(t *testing.T) {
	rt, task, _ := reportFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	workerCanceled := make(chan struct{}, 1)
	rt.reporterRun = func(ctx context.Context, _ agent.Spec, _ agent.Callbacks) (string, error) {
		close(started)
		select {
		case <-ctx.Done():
			workerCanceled <- struct{}{}
			return "", ctx.Err()
		case <-release:
			return validReportOutput(), nil
		}
	}
	rt.startFinalReport(task.ID, "automatic", nil, agent.Spec{})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}
	turnCtx, turnCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	rt.mu.Lock()
	rt.workers = map[string]runtimeWorker{"finished-task-turn": {cancel: turnCancel, done: done}}
	rt.mu.Unlock()
	rt.tick(context.Background())
	if turnCtx.Err() != context.Canceled {
		t.Fatal("scheduler did not close old turn")
	}
	select {
	case <-workerCanceled:
		t.Fatal("task turn canceled independent report")
	default:
	}
	close(done)
	close(release)
	rt.reportWG.Wait()
	current, _ := rt.store.Task(task.ID)
	if current.ReportGeneration.Status != "completed" {
		t.Fatal(current.ReportGeneration)
	}
}

func TestReportGenerateRouteReturnsPromptlyAndSupportsCancellation(t *testing.T) {
	rt, task, _ := reportFixture(t)
	started := make(chan struct{})
	rt.reporterRun = func(ctx context.Context, _ agent.Spec, _ agent.Callbacks) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}
	mux := http.NewServeMux()
	rt.registerReportGeneration(mux)
	response := make(chan int, 1)
	go func() { response <- call(mux, "POST", "/api/tasks/"+task.ID+"/report/generate", "{}").Code }()
	select {
	case code := <-response:
		if code != 200 {
			t.Fatal(code)
		}
	case <-time.After(time.Second):
		t.Fatal("UI request blocked on report model")
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("report not started")
	}
	if w := call(mux, "POST", "/api/tasks/"+task.ID+"/report/generate", "{}"); w.Code != 409 {
		t.Fatal("duplicate report accepted", w.Code)
	}
	if w := call(mux, "POST", "/api/tasks/"+task.ID+"/report/cancel", "{}"); w.Code != 200 || !strings.Contains(w.Body.String(), `"cancel_requested":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	rt.reportWG.Wait()
	current, _ := rt.store.Task(task.ID)
	if current.ReportGeneration.Status != "failed" || !strings.Contains(current.ReportGeneration.Error, "已取消") {
		t.Fatal(current.ReportGeneration)
	}
}

func validReportOutputWithPOC() string {
	return `{"findings":[{"finding_id":"high","trigger":"点击一条测试链接","introduction":"已记录的高危影响","audit":"从入口到问题点的代码位置与数据流","reproduction":"依据宿主原始记录复核测试步骤","impact":"high影响面","remediation":"收紧边界检查","evidence_ids":["proof-high"],"pocs":[{"file":"poc.py","title":"最小复现","usage":"python3 poc.py；默认使用已观察到的地址","content":"#!/usr/bin/env python3\nprint('proof-high')\n","evidence_ids":["proof-high"]}]}]}`
}

func TestReportPOCExportUsesResultDirectoryAndStaysVerifiable(t *testing.T) {
	rt, task, root := reportFixture(t)
	calls := 0
	rt.reporterRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		calls++
		return validReportOutputWithPOC(), nil
	}
	if err := rt.assembleHostReport(task.ID, "run-poc", newSecretSet()); err != nil {
		t.Fatal(err)
	}
	current, _ := rt.store.Task(task.ID)
	if calls != 1 || current.ReportGeneration == nil || len(current.ReportGeneration.POCs) != 1 {
		t.Fatalf("calls=%d job=%+v", calls, current.ReportGeneration)
	}
	asset := current.ReportGeneration.POCs[0]
	if asset.Path != filepath.Join("result", "poc", "high", "poc.py") {
		t.Fatal(asset.Path)
	}
	raw, err := os.ReadFile(filepath.Join(root, asset.Path))
	if err != nil || !strings.Contains(string(raw), "print('proof-high')") {
		t.Fatal(err, string(raw))
	}
	for _, text := range []string{"PoC 文件：result/poc/high/poc.py（最小复现）", "用法：python3 poc.py；默认使用已观察到的地址"} {
		if !strings.Contains(current.Report, text) {
			t.Fatal("missing", text)
		}
	}
	if err := os.WriteFile(filepath.Join(root, asset.Path), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rt.assembleHostReport(task.ID, "run-poc", newSecretSet()); err != nil || calls != 2 {
		t.Fatal("damaged PoC did not trigger regeneration", calls, err)
	}
	current, _ = rt.store.Task(task.ID)
	raw, _ = os.ReadFile(filepath.Join(root, asset.Path))
	if !strings.Contains(string(raw), "proof-high") {
		t.Fatal("PoC not restored", string(raw))
	}
}

func TestReportNarrativePOCValidation(t *testing.T) {
	facts := reportFacts{Detailed: []reportFinding{{ID: "high", EvidenceIDs: []string{"proof-high"}}}}
	output := func(pocs string) string {
		return `{"findings":[{"finding_id":"high","trigger":"点击一条测试链接","introduction":"i","reproduction":"r","impact":"x","remediation":"m","evidence_ids":["proof-high"],"pocs":` + pocs + `}]}`
	}
	good := `{"file":"poc.py","title":"t","usage":"python3 poc.py","content":"print(1)","evidence_ids":["proof-high"]}`
	for name, text := range map[string]string{
		"traversal":      output(`[{"file":"../poc.py","usage":"run","content":"x","evidence_ids":["proof-high"]}]`),
		"binary":         output(`[{"file":"poc.exe","usage":"run","content":"x","evidence_ids":["proof-high"]}]`),
		"missing usage":  output(`[{"file":"poc.py","usage":"","content":"x","evidence_ids":["proof-high"]}]`),
		"empty content":  output(`[{"file":"poc.py","usage":"run","content":"","evidence_ids":["proof-high"]}]`),
		"foreign proof":  output(`[{"file":"poc.py","usage":"run","content":"x","evidence_ids":["proof-other"]}]`),
		"missing proof":  output(`[{"file":"poc.py","usage":"run","content":"x","evidence_ids":[]}]`),
		"duplicate file": output(`[` + good + `,` + good + `]`),
		"too many":       output(`[` + good + `,` + strings.Replace(good, `poc.py`, `poc2.py`, 1) + `,` + strings.Replace(good, `poc.py`, `poc3.py`, 1) + `,` + strings.Replace(good, `poc.py`, `poc4.py`, 1) + `]`),
	} {
		if _, err := validateReportNarrative(text, facts); err == nil {
			t.Fatal("accepted invalid PoC", name)
		}
	}
	fenced := "```sh\\necho proof-high\\n```"
	narrative, err := validateReportNarrative(output(`[{"file":"poc.sh","usage":"bash poc.sh","content":"`+fenced+`","evidence_ids":["proof-high"]}]`), facts)
	if err != nil {
		t.Fatal(err)
	}
	if got := narrative.Findings[0].POCs[0].Content; got != "echo proof-high\n" {
		t.Fatalf("code fence not stripped: %q", got)
	}
	if _, err = validateReportNarrative(output(`[`+good+`]`), facts); err != nil {
		t.Fatal(err)
	}
}

func TestReportWriterRepairsInvalidNarrativeInSameSession(t *testing.T) {
	rt, task, _ := reportFixture(t)
	calls := 0
	threads := []string{}
	rt.reporterRun = func(_ context.Context, spec agent.Spec, _ agent.Callbacks) (string, error) {
		calls++
		threads = append(threads, spec.ThreadID)
		if calls == 1 {
			return `{"summary":"","findings":[]}`, nil
		}
		if !strings.Contains(spec.Prompt, "未通过宿主校验") {
			t.Fatal("repair prompt missing validation detail")
		}
		return validReportOutput(), nil
	}
	if err := rt.assembleHostReport(task.ID, "run-repair", newSecretSet()); err != nil {
		t.Fatal(err)
	}
	current, _ := rt.store.Task(task.ID)
	if calls != 2 || len(threads) != 2 || threads[0] == "" || threads[0] != threads[1] {
		t.Fatal("repair did not reuse the report session", calls, threads)
	}
	if current.ReportGeneration == nil || current.ReportGeneration.Status != "completed" || !strings.Contains(current.Report, "high影响面") {
		t.Fatal(current.ReportGeneration)
	}
}

func TestReportMCPStatusIsTaskScopedAndDoesNotStartModel(t *testing.T) {
	rt, task, _ := reportFixture(t)
	rt.reporterRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		t.Fatal("status query started report model")
		return "", nil
	}
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, session := rt.issueIntelSession(task.ProjectID, task.ID, "", "report-query", newSecretSet())
	defer rt.revokeIntelSession(session)
	w := intelRequest(t, mux, "127.0.0.1:1234", token, "/api/internal/report/generate", map[string]any{"status_only": true})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "report_generation") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = intelRequest(t, mux, "127.0.0.1:1234", token, "/api/internal/report/generate", map[string]any{"status_only": true, "task_id": "foreign-task"})
	if w.Code != 400 {
		t.Fatal("accepted caller-supplied task scope", w.Code)
	}
}
