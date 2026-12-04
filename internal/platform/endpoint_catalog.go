package platform

import (
	"database/sql"
	"strings"
)

type EndpointCatalog struct {
	Items      []EndpointRecord `json:"items"`
	Summary    EndpointSummary  `json:"summary"`
	Matched    int              `json:"matched"`
	Limit      int              `json:"limit"`
	Offset     int              `json:"offset"`
	NextOffset *int             `json:"next_offset"`
}

func prefixedEndpointColumns(prefix string) string {
	cols := strings.Split(endpointColumns, ",")
	for i := range cols {
		cols[i] = prefix + "." + cols[i]
	}
	return strings.Join(cols, ",")
}
func endpointCatalogTx(tx *sql.Tx, pid, tid, q, tested string, limit, offset int) ([]EndpointRecord, EndpointSummary, error) {
	c, e := endpointQueryTx(tx, pid, tid, q, "", tested, limit, offset)
	return c.Items, c.Summary, e
}
func endpointQueryTx(tx *sql.Tx, pid, tid, q, host, tested string, limit, offset int) (EndpointCatalog, error) {
	c := EndpointCatalog{Items: []EndpointRecord{}, Limit: limit, Offset: offset}
	if limit < 1 || limit > 500 || offset < 0 || len(q) > 200 || len(host) > 500 {
		return c, bad("端点分页或筛选参数无效")
	}
	if tested != "" && tested != "true" && tested != "false" {
		return c, bad("tested 只接受 true/false")
	}
	if tid == "" {
		return endpointProjectQueryTx(tx, pid, q, host, tested, limit, offset)
	}
	return endpointTaskQueryTx(tx, pid, tid, q, host, tested, limit, offset, false)
}
func endpointTaskQueryTx(tx *sql.Tx, pid, tid, q, host, tested string, limit, offset int, all bool) (EndpointCatalog, error) {
	c := EndpointCatalog{Items: []EndpointRecord{}, Limit: limit, Offset: offset}
	if !safeStorageID(tid) {
		return c, bad("任务标识无效")
	}
	columns := prefixedEndpointColumns("e")
	projection := `coalesce((SELECT min(ec.created_at) FROM endpoint_checks ec WHERE ec.endpoint_id=e.id AND ec.task_id=jt.value),'')`
	columns = strings.Replace(columns, "e.tested_at", projection, 1)
	columns = strings.Replace(columns, "e.tested_source", `CASE WHEN `+projection+`<>'' THEN 'feature_verified' ELSE '' END`, 1)
	where := " JOIN json_each(e.tasks) jt ON jt.value=? WHERE e.project_id=?"
	args := []any{tid, pid}
	scope := mustProjectScope(tx, pid)
	rows, e := tx.Query("SELECT "+columns+" FROM endpoints e"+where+" ORDER BY e.last_seen DESC,e.id DESC", args...)
	if e != nil {
		return c, e
	}
	matched := []EndpointRecord{}
	for rows.Next() {
		r, err := scanEndpoint(rows.Scan)
		if err != nil {
			rows.Close()
			return c, err
		}
		if tid != "" {
			if _, err = scopedEndpoint(EndpointInput{Host: r.Host, Method: r.Method, Path: r.Path, Scheme: r.Scheme}, scope); err != nil {
				continue
			}
		}
		c.Summary.Total++
		if r.TestedAt != "" {
			c.Summary.Tested++
		}
		if host != "" && !strings.EqualFold(r.Host, host) {
			continue
		}
		if tested == "true" && r.TestedAt == "" || tested == "false" && r.TestedAt != "" {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.Host+"\n"+r.Path+"\n"+r.Title), strings.ToLower(q)) {
			continue
		}
		c.Matched++
		if all || (c.Matched > offset && len(matched) < limit) {
			matched = append(matched, r)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return c, e
	}
	c.Summary.Untested = c.Summary.Total - c.Summary.Tested
	c.Items = matched
	if !all && offset+len(matched) < c.Matched {
		next := offset + len(matched)
		c.NextOffset = &next
	}
	return c, nil
}

func endpointProjectQueryTx(tx *sql.Tx, pid, q, host, tested string, limit, offset int) (EndpointCatalog, error) {
	c := EndpointCatalog{Items: []EndpointRecord{}, Limit: limit, Offset: offset}
	where := " WHERE project_id=?"
	args := []any{pid}
	if host != "" {
		where += " AND lower(host)=lower(?)"
		args = append(args, host)
	}
	if q != "" {
		where += " AND (instr(lower(host),lower(?))>0 OR instr(lower(path),lower(?))>0 OR instr(lower(title),lower(?))>0)"
		args = append(args, q, q, q)
	}
	if tested == "true" {
		where += " AND tested_at<>''"
	} else if tested == "false" {
		where += " AND tested_at=''"
	}
	if e := tx.QueryRow("SELECT count(*),coalesce(sum(tested_at<>''),0) FROM endpoints WHERE project_id=?", pid).Scan(&c.Summary.Total, &c.Summary.Tested); e != nil {
		return c, e
	}
	c.Summary.Untested = c.Summary.Total - c.Summary.Tested
	if e := tx.QueryRow("SELECT count(*) FROM endpoints"+where, args...).Scan(&c.Matched); e != nil {
		return c, e
	}
	args = append(args, limit, offset)
	rows, e := tx.Query("SELECT "+endpointColumns+" FROM endpoints"+where+" ORDER BY last_seen DESC,id DESC LIMIT ? OFFSET ?", args...)
	if e != nil {
		return c, e
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanEndpoint(rows.Scan)
		if err != nil {
			return c, err
		}
		c.Items = append(c.Items, r)
	}
	if e = rows.Err(); e != nil {
		return c, e
	}
	if offset+len(c.Items) < c.Matched {
		next := offset + len(c.Items)
		c.NextOffset = &next
	}
	return c, nil
}
func endpointTaskHandoffTx(tx *sql.Tx, pid, tid string) ([]EndpointRecord, EndpointSummary, error) {
	c, e := endpointTaskQueryTx(tx, pid, tid, "", "", "", 500, 0, true)
	return c.Items, c.Summary, e
}
