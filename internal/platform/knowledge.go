package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const knowledgeBatchLimit = 1000
const knowledgeBytesLimit = 32 << 20

type knowledgeBundle struct {
	Format  string      `json:"format"`
	Version int         `json:"version"`
	Items   []Knowledge `json:"items"`
}
type knowledgeImportResult struct {
	Imported int         `json:"imported"`
	Skipped  int         `json:"skipped"`
	Items    []Knowledge `json:"items"`
}

func normalizeKnowledge(k Knowledge) (Knowledge, error) {
	k.Title = strings.TrimSpace(k.Title)
	k.Category = strings.TrimSpace(k.Category)
	k.Topic = strings.TrimSpace(k.Topic)
	if k.Category == "" {
		k.Category = "未分类"
	}
	if k.Topic == "" {
		k.Topic = "通用"
	}
	if k.Title == "" || strings.TrimSpace(k.Content) == "" {
		return k, bad("知识标题与内容必填")
	}
	for _, field := range []struct {
		value string
		limit int
	}{{k.Title, 1200}, {k.Category, 512}, {k.Topic, 1024}, {k.Content, 1 << 20}, {k.ProjectID, 256}, {k.TaskID, 256}} {
		if !utf8.ValidString(field.value) || strings.ContainsRune(field.value, 0) || len(field.value) > field.limit {
			return k, bad("知识字段编码或长度无效（正文最多 1 MiB）")
		}
	}
	if k.CreatedAt == "" {
		k.CreatedAt = now()
	} else if _, e := time.Parse(time.RFC3339Nano, k.CreatedAt); e != nil {
		return k, bad("知识创建时间必须为 RFC3339 格式")
	}
	return k, nil
}
func knowledgeFingerprint(k Knowledge) [32]byte {
	raw, _ := json.Marshal([]string{k.Category, k.Topic, k.Title, k.Content})
	return sha256.Sum256(raw)
}
func (s *Store) ImportKnowledge(items []Knowledge) (knowledgeImportResult, error) {
	out := knowledgeImportResult{Items: []Knowledge{}}
	if len(items) == 0 || len(items) > knowledgeBatchLimit {
		return out, bad("每批需选择 1–1000 条知识")
	}
	total := 0
	normalized := make([]Knowledge, 0, len(items))
	for i, k := range items {
		var e error
		k, e = normalizeKnowledge(k)
		if e != nil {
			return out, bad(fmt.Sprintf("第 %d 条：%s", i+1, e.Error()))
		}
		total += len(k.Content) + len(k.Title) + len(k.Topic) + len(k.Category)
		if total > knowledgeBytesLimit {
			return out, bad("知识总内容超过 32 MiB")
		}
		normalized = append(normalized, k)
	}
	e := s.transaction(func(tx *sql.Tx) error {
		existing, e := list[Knowledge](tx, "knowledge")
		if e != nil {
			return e
		}
		seen := map[[32]byte]bool{}
		for _, k := range existing {
			seen[knowledgeFingerprint(k)] = true
		}
		for _, k := range normalized {
			fingerprint := knowledgeFingerprint(k)
			if seen[fingerprint] {
				out.Skipped++
				continue
			}
			seen[fingerprint] = true
			// Imported IDs are provenance only; never use them to overwrite local records.
			k.ID = id("knowledge")
			if e = save(tx, "knowledge", k.ID, k); e != nil {
				return e
			}
			out.Items = append(out.Items, k)
			out.Imported++
		}
		return nil
	})
	return out, e
}
func validateKnowledgeIDs(ids []string) error {
	if len(ids) == 0 || len(ids) > knowledgeBatchLimit {
		return bad("需选择 1–1000 条知识")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || len(id) > 256 || seen[id] {
			return bad("知识 ID 为空、重复或过长")
		}
		seen[id] = true
	}
	return nil
}
func (s *Store) selectedKnowledge(ids []string) ([]Knowledge, error) {
	out := []Knowledge{}
	if e := validateKnowledgeIDs(ids); e != nil {
		return out, e
	}
	e := s.transaction(func(tx *sql.Tx) error {
		for _, id := range ids {
			k, e := get[Knowledge](tx, "knowledge", id)
			if e != nil {
				return e
			}
			out = append(out, k)
		}
		return nil
	})
	return out, e
}
func (s *Store) DeleteKnowledge(ids []string) error {
	if e := validateKnowledgeIDs(ids); e != nil {
		return e
	}
	return s.transaction(func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, e := get[Knowledge](tx, "knowledge", id); e != nil {
				return e
			}
		}
		for _, id := range ids {
			if _, e := tx.Exec("DELETE FROM records WHERE kind='knowledge' AND id=?", id); e != nil {
				return e
			}
		}
		return nil
	})
}

// The larger body allowance belongs only to this bounded knowledge import API.
func knowledgeJSONBody(w http.ResponseWriter, r *http.Request, out any) bool {
	typ, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || typ != "application/json" {
		respond(w, 415, nil, &Error{415, "请求必须使用 application/json"})
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, knowledgeBytesLimit)
	decoder := json.NewDecoder(r.Body)
	if e = decoder.Decode(out); e != nil {
		respond(w, 400, nil, bad("知识 JSON 格式或大小无效"))
		return false
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		respond(w, 400, nil, bad("请求必须只包含一个 JSON 对象"))
		return false
	}
	return true
}
func (s *Store) registerKnowledgeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/knowledge/guide", func(w http.ResponseWriter, r *http.Request) {
		text, e := s.knowledgeGuide()
		if e != nil {
			respond(w, 500, nil, e)
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", `inline; filename="README.md"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(text))
	})
	mux.HandleFunc("POST /api/knowledge/import/preview", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, knowledgeBytesLimit+(1<<20))
		if e := r.ParseMultipartForm(2 << 20); e != nil {
			respond(w, 400, nil, bad("导入文件格式无效或超过 32 MiB"))
			return
		}
		defer r.MultipartForm.RemoveAll()
		files := append(r.MultipartForm.File["files"], r.MultipartForm.File["file"]...)
		if len(files) == 0 || len(files) > 100 {
			respond(w, 400, nil, bad("请选择 1–100 个 CSV、JSON 或 ZIP 文件"))
			return
		}
		items := []Knowledge{}
		sources := []string{}
		budget := knowledgeBytesLimit
		for _, header := range files {
			f, e := header.Open()
			if e != nil {
				respond(w, 400, nil, bad("无法读取导入文件"))
				return
			}
			raw, readErr := io.ReadAll(io.LimitReader(f, knowledgeBytesLimit+1))
			f.Close()
			if readErr != nil || len(raw) > knowledgeBytesLimit {
				respond(w, 400, nil, bad("导入文件超过 32 MiB"))
				return
			}
			parsed, e := parseKnowledgeFile(header.Filename, raw, &budget)
			if e != nil {
				respond(w, 400, nil, bad(header.Filename+"："+e.Error()))
				return
			}
			items = append(items, parsed...)
			for range parsed {
				sources = append(sources, header.Filename)
			}
			if len(items) > knowledgeBatchLimit {
				respond(w, 400, nil, bad("每批最多导入 1000 条知识"))
				return
			}
		}
		if len(items) == 0 {
			respond(w, 400, nil, bad("文件中没有知识条目"))
			return
		}
		for i := range items {
			k, e := normalizeKnowledge(items[i])
			if e != nil {
				respond(w, 400, nil, bad(fmt.Sprintf("第 %d 条：%s", i+1, e.Error())))
				return
			}
			items[i] = k
		}
		respond(w, 200, map[string]any{"items": items, "sources": sources, "total": len(items)}, nil)
	})
	mux.HandleFunc("POST /api/knowledge/import", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Items []Knowledge `json:"items"`
		}
		if !knowledgeJSONBody(w, r, &body) {
			return
		}
		value, e := s.ImportKnowledge(body.Items)
		respond(w, 200, value, e)
	})
	mux.HandleFunc("POST /api/knowledge/export", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs    []string `json:"ids"`
			Format string   `json:"format"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		items, e := s.selectedKnowledge(body.IDs)
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		raw, typ, e := exportKnowledge(items, body.Format)
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		w.Header().Set("Content-Type", typ)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="baiz-knowledge.%s"`, body.Format))
		w.Header().Set("Cache-Control", "no-store")
		w.Write(raw)
	})
	mux.HandleFunc("POST /api/knowledge/delete", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"ids"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		e := s.DeleteKnowledge(body.IDs)
		respond(w, 200, map[string]any{"deleted": len(body.IDs)}, e)
	})
	mux.HandleFunc("DELETE /api/knowledge/{id}", func(w http.ResponseWriter, r *http.Request) {
		e := s.DeleteKnowledge([]string{r.PathValue("id")})
		respond(w, 200, map[string]bool{"deleted": true}, e)
	})
}
