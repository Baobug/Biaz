package storage

import (
	"baiz/internal/agent/contract"
	"errors"
	"path/filepath"
	"testing"
)

func TestRevisionAndInboxExactlyOnce(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "runtime.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := contract.State{ID: "s", Phase: "queued"}
	if err = db.Commit(&s, "created", nil); err != nil {
		t.Fatal(err)
	}
	stale := s
	if err = db.Commit(&s, "next", nil); err != nil {
		t.Fatal(err)
	}
	if err = db.Commit(&stale, "late", nil); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if err = db.Enqueue("cmd", "s", "hello"); err != nil {
		t.Fatal(err)
	}
	if err = db.Enqueue("cmd", "s", "hello"); err != nil {
		t.Fatal(err)
	}
	if err = db.Enqueue("cmd", "s", "different"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if err = db.Consume(&s); err != nil {
		t.Fatal(err)
	}
	if err = db.Consume(&s); err != nil {
		t.Fatal(err)
	}
	if len(s.Messages) != 1 {
		t.Fatal("duplicate delivery")
	}
	events, err := db.Events("s", 0)
	if err != nil || len(events) != 3 {
		t.Fatal(events, err)
	}
}
