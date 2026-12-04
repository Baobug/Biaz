package platform

import (
	"baiz/internal/localtime"
	"database/sql"
	"encoding/json"
)

func insertEndpointRecordTx(tx *sql.Tx, r EndpointRecord) error {
	_, e := tx.Exec(`INSERT INTO endpoints(`+endpointColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, r.ID, r.ProjectID, r.Host, r.Method, r.Path, r.Scheme, r.URL, r.Source, r.Title, r.Notes, r.StatusCode, r.ContentType, marshalIDs(r.Tasks), marshalIDs(r.Findings), marshalIDs(r.Features), marshalIDs(r.EvidenceIDs), r.TestedAt, r.TestedSource, r.FirstSeen, r.LastSeen)
	return e
}

// Normalize legacy identities once, retaining old IDs and complete original rows.
// Aliases keep handoff files and model references valid after query variants merge.
func (s *Store) migrateEndpointIdentity() error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var exists int
	if e = tx.QueryRow("SELECT count(*) FROM endpoint_registry_meta WHERE version=1").Scan(&exists); e != nil {
		return e
	}
	if exists > 0 {
		return tx.Commit()
	}
	rows, e := tx.Query(`SELECT ` + endpointColumns + ` FROM endpoints ORDER BY first_seen,id`)
	if e != nil {
		return e
	}
	groups := map[string][]EndpointRecord{}
	order := []string{}
	for rows.Next() {
		r, err := scanEndpoint(rows.Scan)
		if err != nil {
			rows.Close()
			return err
		}
		norm, err := normalizeEndpointInput(EndpointInput{Host: r.Host, Method: r.Method, Path: r.Path, Scheme: r.Scheme, URL: r.URL, Source: r.Source})
		if err != nil {
			continue
		} // Historic malformed observations remain readable as recorded.
		key := r.ProjectID + "\x00" + norm.Host + "\x00" + norm.Method + "\x00" + norm.Path
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], r)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, key := range order {
		members := groups[key]
		r := members[0]
		norm, _ := normalizeEndpointInput(EndpointInput{Host: r.Host, Method: r.Method, Path: r.Path, Scheme: r.Scheme, URL: r.URL, Source: r.Source})
		if len(members) == 1 && r.Host == norm.Host && r.Method == norm.Method && r.Path == norm.Path {
			continue
		}
		r.Host, r.Method, r.Path = norm.Host, norm.Method, norm.Path
		for _, old := range members {
			raw, err := json.Marshal(old)
			if err != nil {
				return err
			}
			if _, e = tx.Exec("INSERT INTO endpoint_aliases(id,endpoint_id,project_id,original) VALUES(?,?,?,?)", old.ID, r.ID, r.ProjectID, raw); e != nil {
				return e
			}
			if _, e = tx.Exec("DELETE FROM endpoints WHERE id=?", old.ID); e != nil {
				return e
			}
			r.Tasks = endpointMergeIDs(marshalIDs(r.Tasks), old.Tasks...)
			r.Findings = endpointMergeIDs(marshalIDs(r.Findings), old.Findings...)
			r.Features = endpointMergeIDs(marshalIDs(r.Features), old.Features...)
			r.EvidenceIDs = endpointMergeIDs(marshalIDs(r.EvidenceIDs), old.EvidenceIDs...)
			if old.TestedAt != "" && (r.TestedAt == "" || localtime.After(r.TestedAt, old.TestedAt)) {
				r.TestedAt, r.TestedSource = old.TestedAt, old.TestedSource
			}
			if localtime.After(old.LastSeen, r.LastSeen) {
				r.LastSeen = old.LastSeen
			}
			if endpointSourceRank(old.Source) > endpointSourceRank(r.Source) {
				r.Source = old.Source
			}
		}
		if e = insertEndpointRecordTx(tx, r); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("INSERT INTO endpoint_registry_meta(version) VALUES(1)"); e != nil {
		return e
	}
	return tx.Commit()
}
