package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func TestAgentReportFileRoundTripWithoutEmbeddingBodyInTask(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	body := "# 完整分析报告\n\n" + strings.Repeat("large-report-body-marker\n", 1000)
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		var h runtimeHandoff
		raw, _ := os.ReadFile(filepath.Join(spec.Workspace, "handoff/backend/context.json"))
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(h.ReportOutput, "report.md")
		if err := workspaceWrite(spec.Workspace, path, []byte(body)); err != nil {
			t.Fatal(err)
		}
		return `{"summary":"完整报告已写入文件","steps":[],"dynamic_validation":{"status":"blocked","detail":"无测试设备"},"findings":[]}`, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, _ := s.Task(task.ID)
	if len(after.ReportFiles) != 3 || after.ReportFiles[1].Status != "published" || after.ReportFiles[2].Format != "docx" || after.ReportFiles[0].Status != "agent_authored" || len(after.Findings) != 0 {
		t.Fatal(after.Status, after.ReportFiles)
	}
	raw, _ := json.Marshal(after)
	if strings.Contains(string(raw), "large-report-body-marker") {
		t.Fatal("large body copied into task state")
	}
	if !strings.Contains(after.Report, "本次测试没有已打通的高危或严重漏洞") {
		t.Fatal("formal report mixed in raw unverified analysis")
	}
	mux := http.NewServeMux()
	s.registerReportFiles(mux)
	path := "/api/tasks/" + task.ID + "/report-files/" + after.ReportFiles[0].ID
	w := call(mux, "GET", path, "")
	if w.Code != 200 || !strings.HasSuffix(w.Body.String(), body) || !strings.Contains(w.Body.String(), "平台核验事实") || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatal(w.Code, w.Body.String())
	}
	other := testTask(t, s, testProject(t, s), "backend")
	if w := call(mux, "GET", "/api/tasks/"+other.ID+"/report-files/"+after.ReportFiles[0].ID, ""); w.Code != 404 {
		t.Fatal("cross-task report leaked", w.Code)
	}
	root, _ := s.taskDirectory(task)
	if err := workspaceWrite(root, after.ReportFiles[0].Path, []byte("changed")); err != nil {
		t.Fatal(err)
	}
	if w := call(mux, "GET", path, ""); w.Code != 409 {
		t.Fatal("changed report served", w.Code)
	}
}

func TestInvalidReportReferencesDoNotDiscardAnalysisOrReadSecrets(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	root, _ := s.taskDirectory(task)
	outside := filepath.Join(t.TempDir(), "private.md")
	os.WriteFile(outside, []byte("outside-private-marker"), 0600)
	workspaceDir(root, "artifacts")
	os.Symlink(outside, filepath.Join(root, "artifacts", "link.md"))
	workspaceWrite(root, "artifacts/oversized.md", []byte(strings.Repeat("x", maxReportBytes+1)))
	secrets := newSecretSet()
	secrets.add("synthetic-platform-secret")
	for _, path := range []string{outside, "artifacts/../.baiz-agent/config.md", "artifacts/link.md", "artifacts/oversized.md"} {
		rt.publishRunReports(task, "backend", "run", root, []agentReportFile{{Path: path}}, secrets, false)
	}
	after, _ := s.Task(task.ID)
	raw, _ := json.Marshal(after)
	if len(after.ReportFiles) != 0 || after.Status != "draft" || strings.Contains(string(raw), "outside-private-marker") {
		t.Fatal(after.Status, after.ReportFiles)
	}
	workspaceWrite(root, "artifacts/good.md", []byte("# report\nsynthetic-platform-secret"))
	rt.publishRunReports(task, "backend", "run", root, []agentReportFile{{Path: "artifacts/good.md"}}, secrets, false)
	after, _ = s.Task(task.ID)
	snapshot, _ := os.ReadFile(filepath.Join(root, after.ReportFiles[0].Path))
	original, _ := os.ReadFile(filepath.Join(root, "artifacts/good.md"))
	if !strings.Contains(string(snapshot), "synthetic-platform-secret") || strings.Contains(string(snapshot), "[REDACTED]") || !strings.Contains(string(original), "synthetic-platform-secret") {
		t.Fatal("publication changed the original credential")
	}
}

func TestFailedRunKeepsAlreadyWrittenReportAsUnreviewedPartial(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		var h runtimeHandoff
		raw, _ := os.ReadFile(filepath.Join(spec.Workspace, "handoff/backend/context.json"))
		json.Unmarshal(raw, &h)
		workspaceWrite(spec.Workspace, filepath.Join(h.ReportOutput, "report.md"), []byte("# 本轮已写分析\n\n证据还未补齐，保留未验证状态。"))
		return "narrative without final JSON", nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, _ := s.Task(task.ID)
	if after.Status != "failed" || len(after.ReportFiles) != 1 || !after.ReportFiles[0].Partial {
		t.Fatal(after.Status, after.ReportFiles)
	}
}
