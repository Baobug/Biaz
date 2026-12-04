package platform

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"

	"baiz/internal/reportdoc"
)

func TestReportSummaryUsesHostRecordsInBothFormats(t *testing.T) {
	facts := reportFacts{
		Detailed: []reportFinding{{ID: "f0", Title: "高危样例", Severity: "high", Description: "高危简述"}},
		Brief:    []reportBrief{{ID: "f1", Title: "中危样例", Severity: "medium", Impact: "影响观察 A"}},
		Pending: []reportPending{
			{ID: "c1", Title: "已观察的差异", Status: "reproduced", Detail: "观察 B，归属待核对", EvidenceIDs: []string{"proof-1"}},
			{ID: "c2", Title: "设备离线", Status: "blocked", Detail: "无法获取响应"},
		},
	}
	doc := buildReportDocument(facts, reportNarrative{Summary: "模型声称本次没有任何问题。"}, now())
	md := string(reportdoc.Markdown(doc))
	word, err := reportdoc.DOCX(doc)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(word), int64(len(word)))
	if err != nil {
		t.Fatal(err)
	}
	xml, err := z.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer xml.Close()
	body, err := io.ReadAll(xml)
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{md, string(body)} {
		overview, details, ok := strings.Cut(output, "第三章 漏洞详情")
		if !ok || strings.Contains(output, "模型声称") {
			t.Fatal("report omitted details or substituted a model conclusion")
		}
		for _, want := range []string{"确认漏洞 2 项", "高危 1 项", "中危 1 项", "见 3.2", "候补漏洞 2 项"} {
			if !strings.Contains(overview, want) {
				t.Fatalf("report overview omitted %q: %s", want, overview)
			}
		}
		for _, want := range []string{"3.1 V-01 高危样例", "3.2 其他已确认漏洞", "V-02", "中危样例", "影响观察 A", "C-01 已观察的差异", "观察 B，归属待核对", "proof-1", "C-02 设备离线", "无法获取响应", "受阻"} {
			if !strings.Contains(details, want) {
				t.Fatalf("report details omitted %q: %s", want, details)
			}
		}
	}
}

func TestReportMarkdownTablesStayValidGFM(t *testing.T) {
	facts := reportFacts{
		Name:     "表格样例",
		Detailed: []reportFinding{{ID: "f0", Title: "带 | 竖线\n换行的标题", Severity: "critical", Description: "第一行\n第二行"}},
		Brief:    []reportBrief{{ID: "f1", Title: "中危样例", Severity: "medium", Impact: "影响 | 观察 A"}},
	}
	raw := string(reportdoc.Markdown(buildReportDocument(facts, reportNarrative{}, now())))
	// Every table opens with a header, a separator of the same width and rows of
	// that width; an escaped pipe is cell text and a cell never spans lines.
	cells := func(line string) int { return len(strings.Split(strings.ReplaceAll(line, `\|`, ""), "|")) - 2 }
	lines := strings.Split(raw, "\n")
	tables := 0
	for i := 1; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "|") || strings.HasPrefix(lines[i-1], "|") {
			continue
		}
		tables++
		separator := strings.Split(strings.Trim(lines[i+1], "| "), "|")
		if !strings.HasPrefix(lines[i+1], "| ---") || len(separator) != cells(lines[i]) {
			t.Fatalf("table header %q is not followed by a matching separator: %q", lines[i], lines[i+1])
		}
		for _, cell := range separator {
			if strings.TrimSpace(cell) != "---" {
				t.Fatalf("separator %q drifted from the header %q", lines[i+1], lines[i])
			}
		}
		for j := i + 2; j < len(lines) && strings.HasPrefix(lines[j], "|"); j++ {
			if cells(lines[j]) != cells(lines[i]) {
				t.Fatalf("ragged row %q: %d of %d columns", lines[j], cells(lines[j]), cells(lines[i]))
			}
		}
	}
	if tables != 3 {
		t.Fatalf("expected the app, finding and brief tables, got %d: %s", tables, raw)
	}
	for _, want := range []string{"| 应用名称 | 表格样例 |", "### 3.1 V-01 带 | 竖线 换行的标题", `| 带 \| 竖线 换行的标题 |`, `影响 \| 观察 A |`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing %q in report: %s", want, raw)
		}
	}
}

func TestReportSummarySeparatesCandidateObservationsFromConfirmedAndCoverage(t *testing.T) {
	task := Task{Goal: "合成检查范围"}
	task.GoalReview = &GoalReview{GoalHash: taskGoalHash(task), Criteria: []GoalCriterion{
		{Requirement: "只读检查完成", Status: "met"},
		{Requirement: "待补的核对", Status: "gap", Detail: "样例材料缺失"},
		{Requirement: "离线检查", Status: "blocked", Detail: "设备离线"},
		{Requirement: "无适用功能", Status: "not_applicable"},
	}}
	facts, _ := initialReportFacts(task)
	facts.Pending = []reportPending{{ID: "c", Title: "已有观察", Status: "reproduced", EvidenceIDs: []string{"e"}}}
	text := string(reportdoc.Markdown(reportdoc.Document{Blocks: reportSummaryBlocks(facts)}))
	for _, part := range []string{"已确认漏洞 0 项", "待确认候选 1 项", "已关联证据 1 项", "已有观察", "未满足的验收条目 2 项", "待补的核对", "离线检查"} {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in %s", part, text)
		}
	}
	task.Goal = "更新后的目标"
	facts, _ = initialReportFacts(task)
	text = string(reportdoc.Markdown(reportdoc.Document{Blocks: reportSummaryBlocks(facts)}))
	if !strings.Contains(text, "尚无当前目标的逐项验收记录") || strings.Contains(text, "待补的核对") {
		t.Fatalf("empty result used old goal criteria: %s", text)
	}
}
