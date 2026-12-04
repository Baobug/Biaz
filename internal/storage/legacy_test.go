package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestLegacyImportIsInertAndDeduplicated(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "legacy.sqlite")
	source, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = source.Exec(`CREATE TABLE records(id TEXT,kind TEXT,body BLOB);INSERT INTO records VALUES('task1','task','{"status":"running","mode":"codex"}'),('key1','runtime_secret','{"secret":"fixture"}')`)
	if err != nil {
		t.Fatal(err)
	}
	source.Close()
	dest, _ := Open(filepath.Join(root, "new.sqlite"))
	defer dest.Close()
	report, err := dest.ImportLegacy(context.Background(), path)
	if err != nil || report.Imported != 1 || report.Skipped != 1 {
		t.Fatal(report, err)
	}
	report, err = dest.ImportLegacy(context.Background(), path)
	if err != nil || report.Imported != 0 {
		t.Fatal(report, err)
	}
	sessions, _ := dest.List()
	if len(sessions) != 0 {
		t.Fatal("legacy import scheduled live work")
	}
}
