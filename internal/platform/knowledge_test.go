package platform

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func sampleKnowledge() []Knowledge {
	return []Knowledge{
		{ID: "original-a", ProjectID: "source-project", TaskID: "source-task", Title: "中文标题，含逗号", Category: "移动安全", Topic: "验证方法", Content: "第一行\r\n第二行\n引号 \"内容\"，逗号\r尾部", CreatedAt: "2026-10-22T00:00:00Z"},
		{ID: "original-b", Title: "=1+1", Category: "通用", Topic: "'原文", Content: "  @SUM(1,2)\n保留原文", CreatedAt: "2026-10-22T00:00:01Z"},
	}
}
func TestKnowledgeFormatsRoundTripAndUnsafeArchiveRejected(t *testing.T) {
	items := sampleKnowledge()
	for _, format := range []string{"csv", "json", "zip"} {
		raw, _, e := exportKnowledge(items, format)
		if e != nil {
			t.Fatal(e)
		}
		budget := knowledgeBytesLimit
		read, e := parseKnowledgeFile("test."+format, raw, &budget)
		if e != nil || !reflect.DeepEqual(read, items) {
			t.Fatalf("%s round trip changed content: %+v %v", format, read, e)
		}
		if format == "csv" && !bytes.Contains(raw, []byte("'=1+1")) {
			t.Fatal("CSV formula cell wasn't escaped")
		}
	}
	for _, file := range []struct{ name, content string }{{"test.csv", "name,body\nwrong,invalid\n"}, {"test.json", `{"version":2,"items":[]}`}, {"test.json", `{"title":"ok","content":{},"category":"x"}`}, {"test.txt", "unsupported"}} {
		budget := knowledgeBytesLimit
		if _, e := parseKnowledgeFile(file.name, []byte(file.content), &budget); e == nil {
			t.Fatal("invalid file accepted", file.name)
		}
	}
	for _, name := range []string{"../escape.json", "/absolute.json", "nested.zip", "link.json"} {
		var buf bytes.Buffer
		writer := zip.NewWriter(&buf)
		header := &zip.FileHeader{Name: name}
		if name == "link.json" {
			header.SetMode(os.ModeSymlink | 0777)
		}
		file, _ := writer.CreateHeader(header)
		file.Write([]byte(`[]`))
		writer.Close()
		budget := knowledgeBytesLimit
		if _, e := parseKnowledgeFile("test.zip", buf.Bytes(), &budget); e == nil {
			t.Fatal("unsafe ZIP accepted", name)
		}
	}
	raw, _, _ := exportKnowledge(items, "zip")
	budget := 8
	if _, e := parseKnowledgeFile("test.zip", raw, &budget); e == nil {
		t.Fatal("ZIP budget ignored")
	}
}
func knowledgePreview(t *testing.T, h http.Handler, files map[string][]byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for name, data := range files {
		part, e := writer.CreateFormFile("files", name)
		if e != nil {
			t.Fatal(e)
		}
		part.Write(data)
	}
	writer.Close()
	req := httptest.NewRequest("POST", "http://127.0.0.1:39190/api/knowledge/import/preview", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}
func TestKnowledgePreviewSelectedImportDedupExportDeleteAndTaskRetrieval(t *testing.T) {
	s := testStore(t)
	h, e := NewHandler(s, t.TempDir(), "127.0.0.1:39190")
	if e != nil {
		t.Fatal(e)
	}
	items := sampleKnowledge()
	a, _, _ := exportKnowledge(items[:1], "csv")
	b, _, _ := exportKnowledge(items[1:], "zip")
	w := knowledgePreview(t, h, map[string][]byte{"one.csv": a, "two.zip": b})
	var preview struct {
		Items   []Knowledge
		Sources []string
	}
	if e = json.Unmarshal(w.Body.Bytes(), &preview); e != nil || w.Code != 200 || len(preview.Items) != 2 || len(preview.Sources) != 2 {
		t.Fatal(w.Code, w.Body, e)
	}
	before, _ := s.State()
	if len(before.Knowledge) != 0 {
		t.Fatal("preview persisted knowledge")
	}
	// One invalid file rejects the whole preview, rather than offering a partial import.
	if w = knowledgePreview(t, h, map[string][]byte{"one.csv": a, "bad.json": []byte("invalid")}); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
	selected := []Knowledge{preview.Items[0]}
	raw, _ := json.Marshal(map[string]any{"items": selected})
	w = call(h, "POST", "/api/knowledge/import", string(raw))
	var imported knowledgeImportResult
	if e = json.Unmarshal(w.Body.Bytes(), &imported); e != nil || w.Code != 200 || imported.Imported != 1 || len(imported.Items) != 1 {
		t.Fatal(w.Code, w.Body, e)
	}
	if imported.Items[0].ID == selected[0].ID || strings.Contains(w.Body.String(), `"status"`) {
		t.Fatal("import reused external ID or exposed publishing", w.Body)
	}
	w = call(h, "POST", "/api/knowledge/import", string(raw))
	var again knowledgeImportResult
	json.Unmarshal(w.Body.Bytes(), &again)
	if w.Code != 200 || again.Imported != 0 || again.Skipped != 1 {
		t.Fatal(w.Code, w.Body)
	}
	ids := []string{imported.Items[0].ID}
	for _, format := range []string{"json", "zip", "csv"} {
		raw, _ := json.Marshal(map[string]any{"ids": ids, "format": format})
		w = call(h, "POST", "/api/knowledge/export", string(raw))
		budget := knowledgeBytesLimit
		roundtrip, e := parseKnowledgeFile("export."+format, w.Body.Bytes(), &budget)
		if w.Code != 200 || e != nil || len(roundtrip) != 1 || roundtrip[0].Content != selected[0].Content {
			t.Fatal(format, w.Code, w.Body, e)
		}
	}
	// New task sessions can retrieve global knowledge without publishing it.
	rt := NewRuntimeIntegration(s, "not-used")
	defer rt.Close()
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, session := rt.issueIntelSession("different-project", "different-task", "q", "run", newSecretSet())
	w = intelRequest(t, mux, "127.0.0.1:1000", token, "/api/internal/knowledge/list", map[string]any{"query": selected[0].Title})
	if w.Code != 200 || !strings.Contains(w.Body.String(), ids[0]) {
		t.Fatal(w.Code, w.Body)
	}
	w = intelRequest(t, mux, "127.0.0.1:1000", token, "/api/internal/knowledge/get", map[string]any{"id": ids[0]})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"read_only":true`) {
		t.Fatal(w.Code, w.Body)
	}
	// Missing IDs make batch deletion atomic; no other record kind can be deleted.
	raw, _ = json.Marshal(map[string]any{"ids": []string{ids[0], "missing"}})
	w = call(h, "POST", "/api/knowledge/delete", string(raw))
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	state, _ := s.State()
	if len(state.Knowledge) != 1 {
		t.Fatal("partial delete occurred")
	}
	w = call(h, "DELETE", "/api/knowledge/"+ids[0], "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w = intelRequest(t, mux, "127.0.0.1:1000", token, "/api/internal/knowledge/get", map[string]any{"id": ids[0]})
	if w.Code != 404 {
		t.Fatal("deleted knowledge still available", w.Code, w.Body)
	}
	rt.revokeIntelSession(session)
	w = intelRequest(t, mux, "127.0.0.1:1000", token, "/api/internal/knowledge/list", map[string]any{})
	if w.Code != 401 {
		t.Fatal("ended session still reads knowledge", w.Code)
	}
	invalid := append(sampleKnowledge(), Knowledge{Title: "invalid"})
	if _, e = s.ImportKnowledge(invalid); e == nil {
		t.Fatal("invalid batch accepted")
	}
	state, _ = s.State()
	if len(state.Knowledge) != 0 {
		t.Fatal("partial import occurred")
	}
}
func TestBaizAgentKnowledgeIsImmediatelyStoredAndLegacyCreationIsIdempotent(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	mutateTask(t, s, task.ID, func(task *Task) { task.Status = "completed"; task.Report = "# 实际执行记录\n\n复核限制" })
	first, e := s.CreateKnowledge(task.ID)
	if e != nil {
		t.Fatal(e)
	}
	second, e := s.CreateKnowledge(task.ID)
	if e != nil || first.ID != second.ID {
		t.Fatal("duplicate task knowledge", first, second, e)
	}
	// Simulate the older random-ID BaizAgent record. The task relation remains the key.
	s.transaction(func(tx *sql.Tx) error {
		tx.Exec("DELETE FROM records WHERE kind='knowledge' AND id=?", first.ID)
		first.ID = "old-random-id"
		return save(tx, "knowledge", first.ID, first)
	})
	legacy, e := s.CreateKnowledge(task.ID)
	if e != nil || legacy.ID != first.ID {
		t.Fatal("legacy task knowledge duplicated", legacy, e)
	}
	state, _ := s.State()
	raw, _ := json.Marshal(state.Knowledge)
	if len(state.Knowledge) != 1 || bytes.Contains(raw, []byte(`"status"`)) {
		t.Fatal("publishing state leaked", string(raw))
	}
}
