package storage

import (
	"baiz/internal/agent/contract"
	"baiz/internal/host"
	"baiz/internal/localtime"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var ErrConflict = errors.New("runtime revision conflict")
var ErrPending = errors.New("session has pending input")
var ErrInactive = errors.New("session is terminal")

type Runtime struct{ DB *sql.DB }

func Open(path string) (*Runtime, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", host.SQLiteURI(path, "_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on&_txlock=immediate"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS agent_sessions(id TEXT PRIMARY KEY,revision INTEGER NOT NULL,body BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS runtime_events(id INTEGER PRIMARY KEY AUTOINCREMENT,session_id TEXT NOT NULL,sequence INTEGER NOT NULL,kind TEXT NOT NULL,at TEXT NOT NULL,data BLOB NOT NULL,UNIQUE(session_id,sequence));
 CREATE TABLE IF NOT EXISTS command_inbox(id TEXT PRIMARY KEY,session_id TEXT NOT NULL,body TEXT NOT NULL,status TEXT NOT NULL DEFAULT 'pending');
 CREATE TABLE IF NOT EXISTS checkpoints(id TEXT PRIMARY KEY,session_id TEXT NOT NULL,revision INTEGER NOT NULL,body BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS runtime_session_events ON runtime_events(session_id,id);
 CREATE TABLE IF NOT EXISTS model_calls(id TEXT PRIMARY KEY,task_id TEXT NOT NULL,session_id TEXT NOT NULL,started_at TEXT NOT NULL,body BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS model_calls_owner ON model_calls(task_id,session_id,started_at);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(path, 0600)
	return &Runtime{db}, nil
}
func (r *Runtime) Close() error { return r.DB.Close() }
func (r *Runtime) Load(id string) (contract.State, error) {
	var s contract.State
	var b []byte
	err := r.DB.QueryRow("SELECT body FROM agent_sessions WHERE id=?", id).Scan(&b)
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	return s, err
}
func (r *Runtime) Commit(s *contract.State, kind string, data any) error {
	tx, err := r.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if s.Phase == "completed" {
		var pending int
		if err = tx.QueryRow("SELECT count(*) FROM command_inbox WHERE session_id=? AND status='pending'", s.ID).Scan(&pending); err != nil {
			return err
		}
		if pending > 0 {
			return ErrPending
		}
	}
	next := *s
	next.Revision++
	next.UpdatedAt = time.Now().In(localtime.Beijing)
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if s.Revision == 0 {
		_, err = tx.Exec("INSERT INTO agent_sessions(id,revision,body) VALUES(?,?,?)", s.ID, next.Revision, b)
	} else {
		var result sql.Result
		result, err = tx.Exec("UPDATE agent_sessions SET revision=?,body=? WHERE id=? AND revision=?", next.Revision, b, s.ID, s.Revision)
		if err == nil {
			n, _ := result.RowsAffected()
			if n != 1 {
				return ErrConflict
			}
		}
	}
	if err != nil {
		return err
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO runtime_events(session_id,sequence,kind,at,data) VALUES(?,?,?,?,?)", s.ID, next.Revision, kind, next.UpdatedAt.Format(time.RFC3339Nano), payload)
	if err != nil {
		return err
	}
	if kind == "context.compacted" {
		_, err = tx.Exec("INSERT INTO checkpoints(id,session_id,revision,body) VALUES(?,?,?,?)", contract.ID("checkpoint"), s.ID, next.Revision, b)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err == nil {
		*s = next
	}
	return err
}
func (r *Runtime) Enqueue(id, session, body string) error {
	tx, err := r.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sid, text string
	err = tx.QueryRow("SELECT session_id,body FROM command_inbox WHERE id=?", id).Scan(&sid, &text)
	if err == nil {
		if sid != session || text != body {
			return ErrConflict
		}
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}
	var raw []byte
	if err = tx.QueryRow("SELECT body FROM agent_sessions WHERE id=?", session).Scan(&raw); err != nil {
		return err
	}
	var state contract.State
	if err = json.Unmarshal(raw, &state); err != nil {
		return err
	}
	switch state.Phase {
	case "completed", "failed", "cancelled":
		return ErrInactive
	}
	if _, err = tx.Exec("INSERT INTO command_inbox(id,session_id,body) VALUES(?,?,?)", id, session, body); err != nil {
		return err
	}
	return tx.Commit()
}

// Consume commits the received input and inbox acknowledgement in one transaction.
func (r *Runtime) Consume(s *contract.State) error {
	tx, err := r.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT id,body FROM command_inbox WHERE session_id=? AND status='pending' ORDER BY rowid", s.ID)
	if err != nil {
		return err
	}
	var ids, inputs []string
	for rows.Next() {
		var id, text string
		if err = rows.Scan(&id, &text); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
		inputs = append(inputs, text)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	next := *s
	next.Messages = append([]contract.Message(nil), s.Messages...)
	for _, v := range inputs {
		next.Messages = append(next.Messages, contract.Message{Role: "user", Text: v})
	}
	next.Revision++
	next.UpdatedAt = time.Now().In(localtime.Beijing)
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	res, err := tx.Exec("UPDATE agent_sessions SET revision=?,body=? WHERE id=? AND revision=?", next.Revision, raw, s.ID, s.Revision)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return ErrConflict
	}
	for _, id := range ids {
		if _, err = tx.Exec("UPDATE command_inbox SET status='consumed' WHERE id=?", id); err != nil {
			return err
		}
	}
	data, _ := json.Marshal(map[string]any{"command_ids": ids})
	_, err = tx.Exec("INSERT INTO runtime_events(session_id,sequence,kind,at,data) VALUES(?,?,'input.received',?,?)", s.ID, next.Revision, next.UpdatedAt.Format(time.RFC3339Nano), data)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		*s = next
	}
	return err
}
func (r *Runtime) Events(id string, after int64) ([]contract.Event, error) {
	rows, err := r.DB.Query("SELECT id,session_id,sequence,kind,at,data FROM runtime_events WHERE session_id=? AND id>? ORDER BY id LIMIT 500", id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contract.Event{}
	for rows.Next() {
		var v contract.Event
		if err = rows.Scan(&v.ID, &v.SessionID, &v.Sequence, &v.Kind, &v.At, &v.Data); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Runtime) List() ([]contract.State, error) {
	rows, err := r.DB.Query("SELECT body FROM agent_sessions ORDER BY rowid DESC LIMIT 200")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contract.State{}
	for rows.Next() {
		var raw []byte
		var s contract.State
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("session decode: %w", err)
		}
		s.Messages = nil
		s.Pending = nil
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Runtime) SearchEvents(id, query string, after int64) ([]contract.Event, error) {
	rows, err := r.DB.Query("SELECT id,session_id,sequence,kind,at,data FROM runtime_events WHERE session_id=? AND id>? AND instr(CAST(data AS TEXT),?)>0 ORDER BY id LIMIT 100", id, after, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contract.Event{}
	for rows.Next() {
		var v contract.Event
		if err = rows.Scan(&v.ID, &v.SessionID, &v.Sequence, &v.Kind, &v.At, &v.Data); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *Runtime) ListChildren(parent string) ([]contract.State, error) {
	return r.listFiltered("json_extract(body,'$.parent_id')=?", parent)
}
func (r *Runtime) ListForTask(task string) ([]contract.State, error) {
	if task == "" {
		return r.List()
	}
	return r.listFiltered("json_extract(body,'$.task_id')=?", task)
}
func (r *Runtime) listFiltered(where string, value string) ([]contract.State, error) {
	rows, err := r.DB.Query("SELECT body FROM agent_sessions WHERE "+where+" ORDER BY rowid DESC LIMIT 200", value)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contract.State{}
	for rows.Next() {
		var raw []byte
		var state contract.State
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &state); err != nil {
			return nil, err
		}
		state.Messages = nil
		state.Pending = nil
		out = append(out, state)
	}
	return out, rows.Err()
}

// DeleteTask removes owned runtime state, including queued inputs and raw event history.
func (r *Runtime) DeleteTask(taskID string) error {
	tx, err := r.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	selector := "SELECT id FROM agent_sessions WHERE json_extract(body,'$.task_id')=?"
	for _, table := range []string{"command_inbox", "checkpoints", "runtime_events", "model_calls"} {
		if _, err = tx.Exec("DELETE FROM "+table+" WHERE session_id IN ("+selector+")", taskID); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM agent_sessions WHERE json_extract(body,'$.task_id')=?", taskID); err != nil {
		return err
	}
	return tx.Commit()
}
