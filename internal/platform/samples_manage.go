package platform

import (
	"database/sql"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (s *Store) RenameSample(sampleID, name string) (Sample, error) {
	var out Sample
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 200 || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 || name == "." || name == ".." {
		return out, bad("样本名称需为 1–200 个字符，不能含路径或控制字符")
	}
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		out, err = get[Sample](tx, "sample", sampleID)
		if err != nil {
			return err
		}
		ext := filepath.Ext(out.Name)
		if ext != "" && !strings.HasSuffix(strings.ToLower(name), strings.ToLower(ext)) {
			name += ext
		}
		out.Name = name
		return save(tx, "sample", sampleID, out)
	})
	return out, err
}
func (s *Store) DeleteSample(sampleID string) error {
	var original, staged string
	err := s.transaction(func(tx *sql.Tx) error {
		sample, err := get[Sample](tx, "sample", sampleID)
		if err != nil {
			return err
		}
		tasks, err := list[Task](tx, "task")
		if err != nil {
			return err
		}
		for _, task := range tasks {
			if sample.TaskID == task.ID {
				return &Error{409, "样本属于已有任务的采集材料，不能删除"}
			}
			for _, ref := range taskSampleIDs(task) {
				if ref == sampleID {
					return &Error{409, fmt.Sprintf("样本正被任务「%s」引用，删除会影响恢复或复核，请先解除引用", task.Name)}
				}
			}
		}
		original, err = s.sampleFile(sample)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil {
			staged = original + ".deleting-" + id("remove")
			if err = os.Rename(original, staged); err != nil {
				return err
			}
		}
		_, err = tx.Exec("DELETE FROM records WHERE kind='sample' AND id=?", sampleID)
		return err
	})
	if err != nil {
		if staged != "" {
			_ = os.Rename(staged, original)
		}
		return err
	}
	if staged != "" {
		if err := os.Remove(staged); err != nil {
			stamp := now()
			_ = s.recordOperation(OperationAudit{Time: stamp, FinishedAt: stamp, Actor: "system", Source: "sample", Action: "sample_delete", Summary: "样本目录记录已删除，原始文件待本机清理", Status: "failure"})
		}
	}
	return nil
}
func (s *Store) registerSampleManagement(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/samples/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		sample, err := s.RenameSample(r.PathValue("id"), body.Name)
		respond(w, 200, sample, err)
	})
	mux.HandleFunc("DELETE /api/samples/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > 0 && !emptyBody(w, r) {
			return
		}
		err := s.DeleteSample(r.PathValue("id"))
		respond(w, 200, map[string]any{"deleted": err == nil}, err)
	})
	mux.HandleFunc("GET /api/samples/{id}/download", func(w http.ResponseWriter, r *http.Request) {
		var sample Sample
		err := s.transaction(func(tx *sql.Tx) error {
			var err error
			sample, err = get[Sample](tx, "sample", r.PathValue("id"))
			return err
		})
		if err != nil {
			respond(w, 404, nil, err)
			return
		}
		path, err := s.sampleFile(sample)
		if err != nil {
			respond(w, 404, nil, &Error{404, "原始样本文件不可用"})
			return
		}
		file, err := os.Open(path)
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		defer file.Close()
		stat, err := file.Stat()
		if err != nil || stat.Size() != sample.Size {
			respond(w, 409, nil, &Error{409, "样本文件大小与记录不一致，请核对材料"})
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": sample.Name}))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, sample.Name, stat.ModTime(), file)
	})
}
