package platform

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
)

func TestLegacyProjectArchiveRemovalPreservesProjectAndTask(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	p := executionProject(t, s, testProject(t, s))
	task := testTask(t, s, p, "backend")
	var legacy map[string]json.RawMessage
	if err = s.transaction(func(tx *sql.Tx) error {
		var e error
		legacy, e = get[map[string]json.RawMessage](tx, "project", p.ID)
		if e != nil {
			return e
		}
		legacy["archived"] = json.RawMessage(`true`)
		legacy["future_metadata"] = json.RawMessage(`{"version":9007199254740993}`)
		return save(tx, "project", p.ID, legacy)
	}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	delete(legacy, "archived")
	for range 2 {
		s, err = Open(root)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.transaction(func(tx *sql.Tx) error {
			saved, e := get[map[string]json.RawMessage](tx, "project", p.ID)
			if e == nil && !reflect.DeepEqual(saved, legacy) {
				t.Fatalf("project metadata changed during migration: %s", saved)
			}
			return e
		}); err != nil {
			t.Fatal(err)
		}
		saved, err := s.Task(task.ID)
		if err != nil || !reflect.DeepEqual(saved, task) {
			t.Fatal("migration changed task history", err)
		}
		if err := s.ValidateContext(p.ID, task.ID, true); err != nil {
			t.Fatal("legacy project remains read-only", err)
		}
		s.Close()
	}
}

func TestProjectAPIHasNoArchiveState(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	h := testHandler(t, s)
	for _, legacy := range []string{`true`, `false`} {
		response := call(h, "PUT", "/api/projects/"+p.ID, `{"name":"unchanged","scope":[],"device_serial":"`+p.DeviceSerial+`","archived":`+legacy+`}`)
		if response.Code != 400 {
			t.Fatal("obsolete archive input accepted", response.Code, response.Body)
		}
	}
	response := call(h, "PUT", "/api/projects/"+p.ID, `{"name":"updated","scope":[],"device_serial":"`+p.DeviceSerial+`"}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body)
	}
	var project map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &project); err != nil {
		t.Fatal(err)
	}
	if _, exists := project["archived"]; exists {
		t.Fatal("response still exposes archive state")
	}
	if _, err := s.CreateTask(p.ID, "new task", "backend", "https://api.baiz.test", "verify"); err != nil {
		t.Fatal("updated project rejects new task", err)
	}
}
