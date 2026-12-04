package platform

import (
	"database/sql"
	"encoding/json"
	"slices"
)

// Each receipt keeps task/run/feature/category and exact matching host evidence.
// A project's historic tested stamp never grants another task coverage.
func recordEndpointFeatureTx(tx *sql.Tx, t Task, runID string, f FeatureCoverage, endpointID string) (EndpointRecord, error) {
	rec, e := endpointByIDTx(tx, t.ProjectID, endpointID)
	if e != nil {
		return rec, e
	}
	tested := false
	for _, check := range f.Checks {
		if f.Module != "backend" || check.Status != "tested" {
			continue
		}
		refs := []string{}
		for _, ref := range check.EvidenceIDs {
			var raw []byte
			var state string
			err := tx.QueryRow("SELECT metadata,state FROM traffic WHERE id=? AND project_id=? AND task_id=? AND run_id=?", ref, t.ProjectID, t.ID, runID).Scan(&raw, &state)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return rec, err
			}
			var flow TrafficEntry
			if err = json.Unmarshal(raw, &flow); err != nil {
				return rec, err
			}
			kind := flow.PayloadKind
			if kind == "" {
				kind = legacyPayloadKind(flow)
			}
			if state != "completed" || kind != "http_plaintext" {
				continue
			}
			norm, err := normalizeEndpointInput(EndpointInput{Host: flow.Host, Method: flow.Method, Path: flow.Path, Scheme: flow.Scheme, URL: flow.URL})
			if err == nil && norm.Host == rec.Host && norm.Method == rec.Method && norm.Path == rec.Path && (rec.Scheme == "" || norm.Scheme == rec.Scheme) {
				refs = append(refs, ref)
			}
		}
		if len(refs) == 0 {
			return rec, bad("端点未匹配本运行真实 HTTP 证据：" + rec.Method + " " + rec.Host + rec.Path)
		}
		_, e = tx.Exec(`INSERT INTO endpoint_checks(endpoint_id,project_id,task_id,run_id,feature_id,category,evidence_ids,detail,created_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(endpoint_id,task_id,run_id,feature_id,category) DO UPDATE SET evidence_ids=excluded.evidence_ids,detail=excluded.detail`, rec.ID, t.ProjectID, t.ID, runID, f.ID, check.Category, marshalIDs(refs), check.Detail, now())
		if e != nil {
			return rec, e
		}
		tested = true
		rec.EvidenceIDs = endpointMergeIDs(marshalIDs(rec.EvidenceIDs), refs...)
	}
	if !slices.Contains(rec.Tasks, t.ID) {
		rec.Tasks = append(rec.Tasks, t.ID)
	}
	if _, e = tx.Exec("UPDATE endpoints SET tasks=?,evidence_ids=? WHERE id=?", marshalIDs(rec.Tasks), marshalIDs(rec.EvidenceIDs), rec.ID); e != nil {
		return rec, e
	}
	rec, e = linkEndpointFeatureTx(tx, t.ProjectID, rec.ID, f.ID, tested)
	if e == nil && tested {
		_, e = tx.Exec("UPDATE endpoints SET tested_source='feature_verified' WHERE id=?", rec.ID)
		rec.TestedSource = "feature_verified"
	}
	return rec, e
}
func endpointByIDTx(tx *sql.Tx, projectID, endpointID string) (EndpointRecord, error) {
	if !safeStorageID(endpointID) {
		return EndpointRecord{}, bad("endpoint 标识无效")
	}
	rec, e := scanEndpoint(tx.QueryRow(`SELECT `+endpointColumns+` FROM endpoints WHERE id=? AND project_id=?`, endpointID, projectID).Scan)
	if e == sql.ErrNoRows {
		rec, e = scanEndpoint(tx.QueryRow(`SELECT `+prefixedEndpointColumns("e")+` FROM endpoints e JOIN endpoint_aliases a ON e.id=a.endpoint_id WHERE a.id=? AND e.project_id=?`, endpointID, projectID).Scan)
	}
	if e == sql.ErrNoRows {
		return rec, bad("endpoint_id 不存在于当前项目")
	}
	return rec, e
}
