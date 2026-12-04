package platform

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// EndpointRecord is one discovered web service or API endpoint, project-scoped
// and deduplicated by (host, method, path). Findings and feature checks anchor
// to it, so per-endpoint test coverage is computed by the host instead of being
// self-reported by the agent.
type EndpointRecord struct {
	ID           string   `json:"id"`
	ProjectID    string   `json:"project_id"`
	Host         string   `json:"host"`
	Method       string   `json:"method"`
	Path         string   `json:"path"`
	Scheme       string   `json:"scheme,omitempty"`
	URL          string   `json:"url,omitempty"`
	Source       string   `json:"source"`
	Title        string   `json:"title,omitempty"`
	Notes        string   `json:"notes,omitempty"`
	StatusCode   int      `json:"status_code,omitempty"`
	ContentType  string   `json:"content_type,omitempty"`
	Tasks        []string `json:"tasks"`
	Findings     []string `json:"findings"`
	Features     []string `json:"features"`
	EvidenceIDs  []string `json:"evidence_ids"`
	TestedAt     string   `json:"tested_at,omitempty"`
	TestedSource string   `json:"tested_source,omitempty"`
	FirstSeen    string   `json:"first_seen"`
	LastSeen     string   `json:"last_seen"`
}

// EndpointInput is what agents or the traffic pipeline feed in; identity is
// host+method+path and everything else is advisory metadata.
type EndpointInput struct {
	Host        string   `json:"host"`
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	Scheme      string   `json:"scheme,omitempty"`
	URL         string   `json:"url,omitempty"`
	Source      string   `json:"source,omitempty"`
	Title       string   `json:"title,omitempty"`
	Notes       string   `json:"notes,omitempty"`
	StatusCode  int      `json:"status_code,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	EvidenceIDs []string `json:"evidence_ids,omitempty"`
}

func (s *Store) initEndpoints() error {
	_, e := s.db.Exec(`CREATE TABLE IF NOT EXISTS endpoints (
	 id TEXT PRIMARY KEY, project_id TEXT NOT NULL,
	 host TEXT NOT NULL, method TEXT NOT NULL, path TEXT NOT NULL,
	 scheme TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '',
	 source TEXT NOT NULL DEFAULT 'manual', title TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '',
	 status_code INTEGER NOT NULL DEFAULT 0, content_type TEXT NOT NULL DEFAULT '',
	 tasks TEXT NOT NULL DEFAULT '[]', findings TEXT NOT NULL DEFAULT '[]', features TEXT NOT NULL DEFAULT '[]',
	 evidence_ids TEXT NOT NULL DEFAULT '[]',
	 tested_at TEXT NOT NULL DEFAULT '', tested_source TEXT NOT NULL DEFAULT '',
	 first_seen TEXT NOT NULL, last_seen TEXT NOT NULL);
	 CREATE UNIQUE INDEX IF NOT EXISTS uq_endpoint ON endpoints(project_id, host, method, path);
	 CREATE INDEX IF NOT EXISTS idx_endpoint_project ON endpoints(project_id, last_seen DESC, id DESC);
 CREATE TABLE IF NOT EXISTS endpoint_checks(endpoint_id TEXT NOT NULL,project_id TEXT NOT NULL,task_id TEXT NOT NULL,run_id TEXT NOT NULL,feature_id TEXT NOT NULL,category TEXT NOT NULL,evidence_ids TEXT NOT NULL,detail TEXT NOT NULL,created_at TEXT NOT NULL,PRIMARY KEY(endpoint_id,task_id,run_id,feature_id,category));
 CREATE INDEX IF NOT EXISTS idx_endpoint_checks_task ON endpoint_checks(project_id,task_id,endpoint_id);
 CREATE TABLE IF NOT EXISTS endpoint_aliases(id TEXT PRIMARY KEY,endpoint_id TEXT NOT NULL,project_id TEXT NOT NULL,original BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS endpoint_registry_meta(version INTEGER PRIMARY KEY);`)
	if e != nil {
		return e
	}
	return s.migrateEndpointIdentity()
}

var endpointSources = []string{"traffic", "decompile", "gui", "manual"}

func endpointMergeIDs(raw string, add ...string) []string {
	ids := []string{}
	_ = json.Unmarshal([]byte(raw), &ids)
	for _, v := range add {
		if v != "" && !slices.Contains(ids, v) {
			ids = append(ids, v)
		}
	}
	if ids == nil {
		ids = []string{}
	}
	return ids
}

func marshalIDs(in []string) string {
	if in == nil {
		in = []string{}
	}
	out, _ := json.Marshal(in)
	return string(out)
}

const endpointColumns = `id,project_id,host,method,path,scheme,url,source,title,notes,status_code,content_type,tasks,findings,features,evidence_ids,tested_at,tested_source,first_seen,last_seen`

func scanEndpoint(scan func(...any) error) (EndpointRecord, error) {
	var rec EndpointRecord
	var tasksRaw, findingsRaw, featuresRaw, evidenceRaw []byte
	e := scan(&rec.ID, &rec.ProjectID, &rec.Host, &rec.Method, &rec.Path, &rec.Scheme, &rec.URL, &rec.Source, &rec.Title, &rec.Notes, &rec.StatusCode, &rec.ContentType, &tasksRaw, &findingsRaw, &featuresRaw, &evidenceRaw, &rec.TestedAt, &rec.TestedSource, &rec.FirstSeen, &rec.LastSeen)
	if e != nil {
		return EndpointRecord{}, e
	}
	_ = json.Unmarshal(tasksRaw, &rec.Tasks)
	_ = json.Unmarshal(findingsRaw, &rec.Findings)
	_ = json.Unmarshal(featuresRaw, &rec.Features)
	_ = json.Unmarshal(evidenceRaw, &rec.EvidenceIDs)
	for _, pair := range []*[]string{&rec.Tasks, &rec.Findings, &rec.Features, &rec.EvidenceIDs} {
		if *pair == nil {
			*pair = []string{}
		}
	}
	return rec, nil
}

// upsertEndpointTx inserts or merges one endpoint inside the caller's
// transaction. taskID/findingID/featureID are unioned into the anchor arrays;
// testedSource non-empty stamps tested_at (host-side coverage truth).
func upsertEndpointTx(tx *sql.Tx, projectID string, in EndpointInput, taskID, findingID, featureID, testedSource string) (EndpointRecord, error) {
	in, e := normalizeEndpointInput(in)
	if e != nil {
		return EndpointRecord{}, e
	}
	stamp := now()
	row := tx.QueryRow(`SELECT `+endpointColumns+` FROM endpoints WHERE project_id=? AND host=? AND method=? AND path=?`, projectID, in.Host, in.Method, in.Path)
	rec, e := scanEndpoint(row.Scan)
	if e == sql.ErrNoRows {
		rec = EndpointRecord{ID: id("endpoint"), ProjectID: projectID, Host: in.Host, Method: in.Method, Path: in.Path,
			Scheme: in.Scheme, URL: in.URL, Source: in.Source, Title: in.Title, Notes: in.Notes,
			StatusCode: in.StatusCode, ContentType: in.ContentType,
			Tasks:       endpointMergeIDs("[]", taskID),
			Findings:    endpointMergeIDs("[]", findingID),
			Features:    endpointMergeIDs("[]", featureID),
			EvidenceIDs: endpointMergeIDs(marshalIDs(in.EvidenceIDs)),
			FirstSeen:   stamp, LastSeen: stamp}
		if testedSource != "" {
			rec.TestedAt, rec.TestedSource = stamp, testedSource
		}
		e = insertEndpointRecordTx(tx, rec)
		return rec, e
	}
	if e != nil {
		return EndpointRecord{}, e
	}
	rec.Tasks = endpointMergeIDs(marshalIDs(rec.Tasks), taskID)
	rec.Findings = endpointMergeIDs(marshalIDs(rec.Findings), findingID)
	rec.Features = endpointMergeIDs(marshalIDs(rec.Features), featureID)
	rec.EvidenceIDs = endpointMergeIDs(marshalIDs(rec.EvidenceIDs), in.EvidenceIDs...)
	if testedSource != "" && rec.TestedAt == "" {
		rec.TestedAt, rec.TestedSource = stamp, testedSource
	}
	if in.Scheme != "" {
		rec.Scheme = in.Scheme
	}
	// Traffic is the strongest liveness proof; "manual" is the default and never
	// downgrades a recorded decompile/gui/traffic source.
	if endpointSourceRank(in.Source) > endpointSourceRank(rec.Source) {
		rec.Source = in.Source
	}
	if in.URL != "" {
		rec.URL = in.URL
	}
	if in.Title != "" {
		rec.Title = in.Title
	}
	if in.Notes != "" {
		rec.Notes = in.Notes
	}
	if in.StatusCode > 0 {
		rec.StatusCode = in.StatusCode
	}
	if in.ContentType != "" {
		rec.ContentType = in.ContentType
	}
	rec.LastSeen = stamp
	_, e = tx.Exec(`UPDATE endpoints SET scheme=?,url=?,source=?,title=?,notes=?,status_code=?,content_type=?,tasks=?,findings=?,features=?,evidence_ids=?,tested_at=?,tested_source=?,last_seen=? WHERE id=?`,
		rec.Scheme, rec.URL, rec.Source, rec.Title, rec.Notes, rec.StatusCode, rec.ContentType,
		marshalIDs(rec.Tasks), marshalIDs(rec.Findings), marshalIDs(rec.Features), marshalIDs(rec.EvidenceIDs), rec.TestedAt, rec.TestedSource, rec.LastSeen, rec.ID)
	return rec, e
}

// linkEndpointFeatureTx anchors an existing endpoint (by ID, project-scoped) to
// a feature record; markTested stamps host-side coverage truth.
func linkEndpointFeatureTx(tx *sql.Tx, projectID, endpointID, featureID string, markTested bool) (EndpointRecord, error) {
	rec, e := endpointByIDTx(tx, projectID, endpointID)
	if e != nil {
		return rec, e
	}
	rec.Features = endpointMergeIDs(marshalIDs(rec.Features), featureID)
	if markTested && rec.TestedAt == "" {
		rec.TestedAt, rec.TestedSource = now(), "feature"
	}
	_, e = tx.Exec(`UPDATE endpoints SET features=?,tested_at=?,tested_source=?,last_seen=? WHERE id=?`, marshalIDs(rec.Features), rec.TestedAt, rec.TestedSource, now(), rec.ID)
	return rec, e
}

type EndpointSummary struct {
	Total    int `json:"total"`
	Tested   int `json:"tested"`
	Untested int `json:"untested"`
}

func (s *Store) registerEndpointRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/endpoints", func(w http.ResponseWriter, r *http.Request) {
		value, e := s.endpointPage(r.URL.Query())
		respond(w, 200, value, e)
	})
}

func (s *Store) endpointPage(query url.Values) (map[string]any, error) {
	projectID := query.Get("project_id")
	if projectID == "" {
		return nil, bad("缺少 project_id")
	}
	limit, offset := 200, 0
	for key, target := range map[string]*int{"limit": &limit, "offset": &offset} {
		if raw := query.Get(key); raw != "" {
			n, e := strconv.Atoi(raw)
			if e != nil || n < 0 || (key == "limit" && (n < 1 || n > 500)) {
				return nil, bad("分页参数不合法")
			}
			*target = n
		}
	}
	q, tested, taskID := query.Get("q"), query.Get("tested"), query.Get("task_id")
	if len(q) > 200 || (tested != "" && tested != "true" && tested != "false") || len(taskID) > 100 {
		return nil, bad("筛选参数过长")
	}
	var catalog EndpointCatalog
	e := s.transaction(func(tx *sql.Tx) error {
		if _, err := get[Project](tx, "project", projectID); err != nil {
			return err
		}
		var err error
		catalog, err = endpointQueryTx(tx, projectID, taskID, q, query.Get("host"), tested, limit, offset)
		return err
	})
	if e != nil {
		return nil, e
	}
	return map[string]any{"items": catalog.Items, "summary": catalog.Summary, "matched": catalog.Matched, "limit": limit, "offset": offset, "next_offset": catalog.NextOffset}, nil
}
