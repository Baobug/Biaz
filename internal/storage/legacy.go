package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"

	"baiz/internal/host"
	"baiz/internal/localtime"
)

type LegacyReport struct {
	Imported int    `json:"imported"`
	Skipped  int    `json:"skipped"`
	Source   string `json:"source"`
}

// ImportLegacy archives inert JSON records. It never imports credentials, schedules executions or opens source artifacts.
func (r *Runtime) ImportLegacy(ctx context.Context, path string) (LegacyReport, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return LegacyReport{}, err
	}
	report := LegacyReport{Source: path}
	source, err := sql.Open("sqlite3", host.SQLiteURI(path, "mode=ro&_query_only=true&_busy_timeout=5000"))
	if err != nil {
		return report, err
	}
	defer source.Close()
	read, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, err
	}
	defer read.Rollback()
	rows, err := read.QueryContext(ctx, "SELECT id,kind,body FROM records ORDER BY id")
	if err != nil {
		return report, err
	}
	defer rows.Close()
	_, err = r.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS legacy_archive(source TEXT NOT NULL,kind TEXT NOT NULL,id TEXT NOT NULL,digest TEXT NOT NULL,body BLOB NOT NULL,imported_at TEXT NOT NULL,PRIMARY KEY(source,kind,id,digest))`)
	if err != nil {
		return report, err
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	skip := map[string]bool{"runtime_secret": true, "device_ca": true, "device_environment_lease": true, "runtime_session": true}
	for rows.Next() {
		var id, kind string
		var body []byte
		if err = rows.Scan(&id, &kind, &body); err != nil {
			return report, err
		}
		if skip[kind] || len(body) > 32<<20 {
			report.Skipped++
			continue
		}
		if !json.Valid(body) {
			return report, fmt.Errorf("invalid legacy JSON: %s/%s", kind, id)
		}
		hash := sha256.Sum256(body)
		result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO legacy_archive(source,kind,id,digest,body,imported_at) VALUES(?,?,?,?,?,?)", path, kind, id, hex.EncodeToString(hash[:]), body, localtime.Stamp())
		if err != nil {
			return report, err
		}
		count, _ := result.RowsAffected()
		if count == 1 {
			report.Imported++
		} else {
			report.Skipped++
		}
	}
	if err = rows.Err(); err != nil {
		return report, err
	}
	err = tx.Commit()
	return report, err
}
