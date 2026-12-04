package platform

import (
	"baiz/internal/research"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
)

// IntelInput describes an observation, technical asset, interface or credential.
// Value is returned verbatim. Secret types are encrypted only at rest.
const intelEnvelope = "baiz-intel-v2\n"

type IntelInput struct {
	Details   *IntelDetails    `json:"details,omitempty"`
	Research  *research.Record `json:"research,omitempty"`
	ProjectID string           `json:"project_id"`
	TaskID    string           `json:"task_id"`
	Type      string           `json:"type"`
	Name      string           `json:"name"`
	Value     string           `json:"value"`
	Version   string           `json:"version"`
	Asset     string           `json:"asset"`
	Method    string           `json:"method"`
	Notes     string           `json:"notes"`
	Source    string           `json:"source"`
}

func validateIntel(in *IntelInput) error {
	if e := validateIntelDetails(in.Details); e != nil {
		return e
	}
	if e := research.Validate(in.Research); e != nil {
		return bad(e.Error())
	}
	if in.Research != nil && in.Research.Truth == research.True && strings.TrimSpace(in.Source) == "" && len(in.Research.EvidenceIDs) == 0 {
		return bad("已成立的研究观察或转换需要来源或证据引用")
	}
	in.Type = strings.ToLower(strings.TrimSpace(in.Type))
	in.Name = strings.TrimSpace(in.Name)
	in.Version = strings.TrimSpace(in.Version)
	in.Asset = strings.TrimSpace(in.Asset)
	in.Method = strings.ToUpper(strings.TrimSpace(in.Method))
	for _, field := range []struct {
		name, value string
		limit       int
	}{
		{"type", in.Type, 80}, {"value", in.Value, 64 << 10}, {"name", in.Name, 240},
		{"version", in.Version, 200}, {"asset", in.Asset, 4000}, {"method", in.Method, 16},
		{"notes", in.Notes, 16000}, {"source", in.Source, 4000},
	} {
		if (field.name == "type" || field.name == "value") && strings.TrimSpace(field.value) == "" {
			return bad(field.name + " 字段不能为空")
		}
		if size := len(field.value); size > field.limit {
			return bad(fmt.Sprintf("%s 字段为 %d 字节，上限 %d 字节", field.name, size, field.limit))
		}
	}
	if in.Method != "" && !map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true, "OPTIONS": true, "TRACE": true, "CONNECT": true}[in.Method] {
		return bad("method 字段仅接受 GET、POST、PUT、PATCH、DELETE、HEAD、OPTIONS、TRACE、CONNECT 或留空")
	}
	return nil
}
func intelScope(in IntelInput, p Project) string {
	target := in.Asset
	if target == "" {
		switch in.Type {
		case "ip", "domain", "url", "api", "endpoint", "web_service":
			target = in.Value
		}
	}
	if target == "" {
		return "unassessed"
	}
	if !strings.Contains(target, "://") {
		target = "https://" + target
	}
	if _, e := parseTarget(target, false); e != nil {
		return "unassessed"
	}
	if targetInScope(target, p.Scope) {
		return "in_scope"
	}
	return "out_of_scope"
}
func (s *Store) decodeIntel(body, sealed []byte) (Intelligence, error) {
	var item Intelligence
	if e := json.Unmarshal(body, &item); e != nil {
		return item, e
	}
	if len(sealed) > 0 {
		n := s.aead.NonceSize()
		if len(sealed) < n {
			return item, fmt.Errorf("情报密文损坏")
		}
		raw, e := s.aead.Open(nil, sealed[:n], sealed[n:], []byte(item.ID+":"+item.ProjectID+":"+item.TaskID))
		if e != nil {
			return item, fmt.Errorf("情报解密失败，请核对 secret.key")
		}
		if bytes.HasPrefix(raw, []byte(intelEnvelope)) {
			var original Intelligence
			if e = json.Unmarshal(raw[len(intelEnvelope):], &original); e != nil {
				return item, e
			}
			if original.ID != item.ID || original.ProjectID != item.ProjectID || original.TaskID != item.TaskID {
				return item, fmt.Errorf("情报内容与归属不匹配")
			}
			item = original
		} else {
			item.Value = string(raw)
		}
		item.Encrypted = true
	}
	item.Masked = false
	return item, nil
}
func (s *Store) intelRecords(tx *sql.Tx) ([]Intelligence, error) {
	return s.scopedIntelRecords(tx, "", "")
}
func (s *Store) scopedIntelRecords(tx *sql.Tx, projectID, taskID string) ([]Intelligence, error) {
	items := []Intelligence{}
	where, args := "1=1", []any{}
	if projectID != "" {
		where += " AND json_extract(body,'$.project_id')=?"
		args = append(args, projectID)
	}
	if taskID != "" {
		where += " AND json_extract(body,'$.task_id')=?"
		args = append(args, taskID)
	}
	rows, e := tx.Query("SELECT body,ciphertext FROM intelligence WHERE "+where+" ORDER BY rowid DESC", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var body, sealed []byte
		if e = rows.Scan(&body, &sealed); e != nil {
			return nil, e
		}
		item, e := s.decodeIntel(body, sealed)
		if e != nil {
			return nil, e
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func (s *Store) CreateIntel(projectID, taskID, kind, value, source string) (Intelligence, error) {
	return s.CreateIntelRecord(IntelInput{ProjectID: projectID, TaskID: taskID, Type: kind, Value: value, Source: source})
}
func (s *Store) CreateIntelRecord(in IntelInput) (Intelligence, error) {
	return s.saveIntelRecord("", in)
}
func (s *Store) UpdateIntel(recordID string, in IntelInput) (Intelligence, error) {
	return s.saveIntelRecord(recordID, in)
}
func (s *Store) saveIntelRecord(recordID string, in IntelInput) (Intelligence, error) {
	var out Intelligence
	if e := validateIntel(&in); e != nil {
		return out, e
	}
	e := s.transaction(func(tx *sql.Tx) error {
		created := now()
		if recordID != "" {
			var body, sealed []byte
			e := tx.QueryRow("SELECT body,ciphertext FROM intelligence WHERE id=?", recordID).Scan(&body, &sealed)
			if e == sql.ErrNoRows {
				return errNotFound
			}
			if e != nil {
				return e
			}
			old, e := s.decodeIntel(body, sealed)
			if e != nil {
				return e
			}
			if in.ProjectID != "" && in.ProjectID != old.ProjectID || in.TaskID != "" && in.TaskID != old.TaskID {
				return &Error{403, "情报不属于指定项目 / 任务"}
			}
			in.ProjectID = old.ProjectID
			in.TaskID = old.TaskID
			created = old.CreatedAt
		}
		p, _, e := contextInTx(tx, in.ProjectID, in.TaskID, true)
		if e != nil {
			return e
		}
		if in.Research != nil && len(in.Research.EvidenceIDs) > 0 {
			if in.TaskID == "" {
				return bad("研究证据引用需要关联任务")
			}
			task, e := get[Task](tx, "task", in.TaskID)
			if e != nil {
				return e
			}
			known := map[string]bool{}
			for _, evidence := range task.Evidence {
				known[evidence.ID] = true
			}
			for _, command := range task.Commands {
				known[command.ID] = true
				known[command.ItemID] = true
			}
			for _, attempt := range task.ValidationAttempts {
				known[attempt.ID] = true
			}
			for _, file := range task.ReportFiles {
				known[file.ID] = true
			}
			rows, e := tx.Query(`SELECT id FROM records WHERE kind IN ('probe_event','probe_server','traffic_capture','device_ui_action','device_ui_snapshot','runtime_run') AND json_extract(body,'$.task_id')=?`, in.TaskID)
			if e != nil {
				return e
			}
			for rows.Next() {
				var rid string
				if e = rows.Scan(&rid); e != nil {
					break
				}
				known[rid] = true
			}
			closeErr := rows.Err()
			rows.Close()
			if e == nil {
				e = closeErr
			}
			if e != nil {
				return e
			}
			// Citing run-scoped evidence (commands, probe events) is normal; a
			// whole-batch rejection here wedged runs because task.Evidence stays
			// empty through reverse modules. Strip unknown refs, keep the record.
			refs := make([]string, 0, len(in.Research.EvidenceIDs))
			dropped := []string{}
			for _, ref := range in.Research.EvidenceIDs {
				if !known[ref] {
					var count int
					if err := tx.QueryRow("SELECT count(*) FROM traffic WHERE id=? AND task_id=? AND project_id=?", ref, in.TaskID, in.ProjectID).Scan(&count); err != nil {
						return err
					}
					known[ref] = count > 0
				}
				if known[ref] {
					refs = append(refs, ref)
				} else if len(dropped) < 8 {
					dropped = append(dropped, ref)
				}
			}
			in.Research.EvidenceIDs = refs
			if len(dropped) > 0 {
				in.Notes += "\n宿主证据自愈：以下引用未见于本任务证据索引，已剔除并保留原观察：" + strings.Join(dropped, "、")
			}
		}
		if err := healAppSurfaceRefsTx(tx, &in); err != nil {
			return err
		}
		if recordID == "" {
			recordID = id("intel")
		}
		out = Intelligence{Details: in.Details, Research: in.Research, ID: recordID, ProjectID: in.ProjectID, TaskID: in.TaskID, Type: in.Type, Name: in.Name, Value: in.Value, Version: in.Version, Asset: in.Asset, Method: in.Method, Notes: in.Notes, Source: in.Source, Encrypted: secretType(in.Type), ScopeStatus: intelScope(in, p), CreatedAt: created, UpdatedAt: now()}
		if _, e = tx.Exec("DELETE FROM intelligence WHERE id=?", recordID); e != nil {
			return e
		}
		return s.putIntel(tx, out, in.Value)
	})
	return out, e
}
func (s *Store) registerIntelRoutes(mux *http.ServeMux) {
	s.registerResearchRoutes(mux)
	mux.HandleFunc("POST /api/intelligence", func(w http.ResponseWriter, r *http.Request) {
		var in IntelInput
		if !jsonBody(w, r, &in) {
			return
		}
		v, e := s.CreateIntelRecord(in)
		respond(w, 201, v, e)
	})
	mux.HandleFunc("PUT /api/intelligence/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in IntelInput
		if !jsonBody(w, r, &in) {
			return
		}
		v, e := s.UpdateIntel(r.PathValue("id"), in)
		respond(w, 200, v, e)
	})
	mux.HandleFunc("DELETE /api/intelligence/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		e := s.transaction(func(tx *sql.Tx) error {
			var body []byte
			e := tx.QueryRow("SELECT body FROM intelligence WHERE id=?", r.PathValue("id")).Scan(&body)
			if e == sql.ErrNoRows {
				return errNotFound
			}
			if e != nil {
				return e
			}
			var item Intelligence
			if e = json.Unmarshal(body, &item); e != nil {
				return e
			}
			if e = optionalContextInTx(tx, r.URL.Query().Get("project_id"), r.URL.Query().Get("task_id"), true); e != nil {
				return e
			}
			if pid := r.URL.Query().Get("project_id"); pid != "" && pid != item.ProjectID {
				return &Error{403, "情报不属于指定项目"}
			}
			if tid := r.URL.Query().Get("task_id"); tid != "" && tid != item.TaskID {
				return &Error{403, "情报不属于指定任务"}
			}
			if _, _, e = contextInTx(tx, item.ProjectID, item.TaskID, true); e != nil {
				return e
			}
			_, e = tx.Exec("DELETE FROM intelligence WHERE id=?", item.ID)
			return e
		})
		respond(w, 200, map[string]bool{"deleted": e == nil}, e)
	})
}
func sameIntelFact(a Intelligence, b IntelInput) bool {
	return a.Type == b.Type && a.Value == b.Value && a.Asset == b.Asset && a.Version == b.Version && a.Method == b.Method && reflect.DeepEqual(a.Research, b.Research)
}
