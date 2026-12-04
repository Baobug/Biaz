package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const maxReportBytes = 2 << 20

type agentReportFile struct {
	Path  string `json:"path"`
	Title string `json:"title,omitempty"`
	Kind  string `json:"kind,omitempty"`
}
type TaskReportFile struct {
	Format       string   `json:"format,omitempty"`
	ID           string   `json:"id"`
	Module       string   `json:"module"`
	RunID        string   `json:"run_id"`
	Title        string   `json:"title"`
	Kind         string   `json:"kind"`
	Path         string   `json:"path"`
	SourcePath   string   `json:"source_path"`
	SHA256       string   `json:"sha256"`
	Bytes        int      `json:"bytes"`
	Partial      bool     `json:"partial,omitempty"`
	Status       string   `json:"status"`
	CreatedAt    string   `json:"created_at"`
	ReviewIssues []string `json:"review_issues,omitempty"`
}

func runReportDirectory(module, runID string) string {
	return filepath.Join("artifacts", "reports", module, runID)
}

func readReportSource(workspace, path string) ([]byte, error) {
	path = filepath.FromSlash(path)
	if filepath.IsAbs(path) || filepath.Clean(path) != path || !strings.HasPrefix(path, "artifacts"+string(filepath.Separator)) || strings.ToLower(filepath.Ext(path)) != ".md" {
		return nil, bad("只允许当前任务 artifacts/ 下的 Markdown")
	}
	r, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	current := ""
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if part == "" || strings.HasPrefix(part, ".") {
			return nil, bad("报告路径包含隐藏目录或穿越")
		}
		current = filepath.Join(current, part)
		info, e := r.Lstat(current)
		if e != nil {
			return nil, e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, bad("报告不能包含符号链接")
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
	if !info.Mode().IsRegular() || info.Size() > maxReportBytes {
		return nil, bad("报告须为不超过2 MiB的普通文件")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxReportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxReportBytes || !utf8.Valid(raw) || len(strings.TrimSpace(string(raw))) == 0 {
		return nil, bad("报告为空、超限或不是 UTF-8")
	}
	return raw, nil
}

func (rt *RuntimeIntegration) publishRunReports(task Task, module, runID, workspace string, requested []agentReportFile, secrets *secretSet, partial bool) {
	if !safeStorageID(runID) {
		return
	}
	if current, err := rt.store.Task(task.ID); err == nil {
		task = current
	}
	implicit := len(requested) == 0
	if implicit {
		requested = []agentReportFile{{Path: filepath.Join(runReportDirectory(module, runID), "report.md")}}
	}
	warnings := []string{}
	if len(requested) > 4 {
		warnings = append(warnings, "单轮报告索引超过4份，只登记前4份；其他原文件保留。")
		requested = requested[:4]
	}
	published := []TaskReportFile{}
	seen := map[string]bool{}
	for i, ref := range requested {
		if seen[ref.Path] {
			continue
		}
		seen[ref.Path] = true
		kind := ref.Kind
		if kind == "" {
			kind = "analysis"
		}
		if kind != "analysis" && kind != "coverage" && kind != "reproduction" {
			warnings = append(warnings, fmt.Sprintf("第%d份报告的类型无效，未登记。", i+1))
			continue
		}
		raw, err := readReportSource(workspace, ref.Path)
		if err != nil {
			if implicit && errors.Is(err, os.ErrNotExist) {
				continue
			}
			warnings = append(warnings, fmt.Sprintf("第%d份报告路径、编码、大小或文件状态无效，未登记。", i+1))
			continue
		}
		issues := reportFactIssues(string(raw), task)
		header := taskReportFacts(task)
		for _, issue := range issues {
			header += "\n平台复核提示：" + issue + "\n"
		}
		raw = []byte(header + "\n---\n\n" + string(raw))
		if len(raw) > maxReportBytes {
			warnings = append(warnings, "报告超出大小限制，未登记。")
			continue
		}
		hash := sha256.Sum256(raw)
		digest := hex.EncodeToString(hash[:])
		keyHash := sha256.Sum256([]byte(runID + "\x00" + ref.Path + "\x00" + digest))
		key := "reportfile_" + hex.EncodeToString(keyHash[:12])
		path := filepath.Join("artifacts", "report-files", key+".md")
		if err = workspaceWrite(workspace, path, raw); err != nil {
			warnings = append(warnings, "报告快照发布失败，原分析文件保留。")
			continue
		}
		title := truncateText(ref.Title, 240)
		if title == "" {
			title = moduleName(module) + "分析报告"
		}
		published = append(published, TaskReportFile{ID: key, Module: module, RunID: runID, Title: title, Kind: kind, Path: path, SourcePath: ref.Path, SHA256: digest, Bytes: len(raw), Partial: partial, Status: "agent_authored", CreatedAt: now(), ReviewIssues: issues})
	}
	if len(published) == 0 && len(warnings) == 0 {
		return
	}
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		if current.ProjectID != task.ProjectID || current.Status == "deleting" {
			return nil
		}
		for _, report := range published {
			found := false
			for _, old := range current.ReportFiles {
				found = found || old.ID == report.ID
			}
			if found {
				continue
			}
			if len(current.ReportFiles) >= 32 {
				warnings = append(warnings, "任务报告索引已达32份，新增原文件仍保留。")
				break
			}
			current.ReportFiles = append(current.ReportFiles, report)
			event(&current, "report_file", "已登记完整报告（待复核）："+report.Title)
		}
		if len(warnings) > 0 {
			current.Evidence = append(current.Evidence, Evidence{ID: id("evidence"), Module: module, Kind: "report_index", Title: "报告文件登记限制（平台）", Content: strings.Join(warnings, "\n"), CreatedAt: now()})
		}
		return save(tx, "task", current.ID, current)
	})
}

func taskReportFileLinks(task Task) string {
	if len(task.ReportFiles) == 0 {
		return ""
	}
	text := "\n## 完整分析报告文件\n\n下列文件由 Agent 编写，尚待复核；文件登记不代表漏洞成立。\n"
	for _, r := range task.ReportFiles {
		text += fmt.Sprintf("\n- [%s](/api/tasks/%s/report-files/%s) · %s · %d 字节\n", r.ID, task.ID, r.ID, r.Module, r.Bytes)
	}
	return text
}

func (s *Store) registerReportFiles(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/{id}/result-assets/{asset}", func(w http.ResponseWriter, r *http.Request) {
		task, err := s.Task(r.PathValue("id"))
		if err != nil || task.ReportGeneration == nil {
			respond(w, 404, nil, errNotFound)
			return
		}
		path := filepath.Join("result", "screenshots", r.PathValue("asset"))
		var expected string
		for _, a := range task.ReportGeneration.Assets {
			if a.Path == path {
				expected = a.SHA256
				break
			}
		}
		if expected == "" {
			respond(w, 404, nil, errNotFound)
			return
		}
		root, err := s.taskDirectory(task)
		if err != nil {
			respond(w, 409, nil, err)
			return
		}
		raw, err := readReportAsset(root, path, 8<<20, expected)
		if err != nil {
			respond(w, 409, nil, conflict("报告截图已不可用或改变"))
			return
		}
		w.Header().Set("Content-Type", http.DetectContentType(raw))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("GET /api/tasks/{id}/report-files/{report}", func(w http.ResponseWriter, r *http.Request) {
		task, err := s.Task(r.PathValue("id"))
		if err != nil {
			respond(w, 404, nil, err)
			return
		}
		var report *TaskReportFile
		for _, ref := range task.ReportFiles {
			if ref.ID == r.PathValue("report") {
				v := ref
				report = &v
				break
			}
		}
		if report == nil {
			respond(w, 404, nil, errNotFound)
			return
		}
		workspace, err := s.taskDirectory(task)
		if err != nil {
			respond(w, 409, nil, &Error{409, "任务工作目录不可用"})
			return
		}
		var raw []byte
		if report.Kind == "final" && strings.HasPrefix(filepath.ToSlash(report.Path), "result/") && (report.Format == "markdown" || report.Format == "docx") {
			raw, err = readReportAsset(workspace, report.Path, 64<<20, report.SHA256)
		} else {
			raw, err = readReportSource(workspace, report.Path)
		}
		if err != nil {
			respond(w, 409, nil, &Error{409, "报告快照已不可用，原任务记录保留"})
			return
		}
		hash := sha256.Sum256(raw)
		if len(raw) != report.Bytes || hex.EncodeToString(hash[:]) != report.SHA256 {
			respond(w, 409, nil, &Error{409, "报告快照已改变，拒绝提供与登记证据不一致的内容"})
			return
		}
		disposition := "inline"
		if r.URL.Query().Get("download") == "1" {
			disposition = "attachment"
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		name := report.ID + ".md"
		if report.Kind == "final" {
			name = filepath.Base(report.Path)
			if report.Format == "docx" {
				w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
				disposition = "attachment"
			}
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.WriteHeader(200)
		_, _ = w.Write(raw)
	})
}
