package platform

import (
	"baiz/internal/agent/contract"
	"baiz/internal/storage"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeRuntimeAPIStateInboxAndEventCursor(t *testing.T) {
	s := testStore(t)
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	db, err := storage.Open(filepath.Join(s.Root, "agent.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	state := contract.State{ID: "native_session", TaskID: "task1", Phase: "streaming"}
	if err = db.Commit(&state, "session.created", map[string]string{"hello": "fixture"}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	rt.registerNativeRuntime(mux)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "/api/agent/sessions?task_id=other", ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	for i := 0; i < 2; i++ {
		w := request("POST", "/api/agent/sessions/native_session/steer", `{"command_id":"once","message":"new evidence"}`)
		if w.Code != 202 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := request("POST", "/api/agent/sessions/native_session/steer", `{"command_id":"once","message":"different"}`); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if err = db.Consume(&state); err != nil {
		t.Fatal(err)
	}
	if len(state.Messages) != 1 {
		t.Fatal("input duplicated")
	}
	w := request("GET", "/api/agent/sessions/native_session/events", "")
	var events []contract.Event
	if err = json.Unmarshal(w.Body.Bytes(), &events); err != nil || len(events) != 2 {
		t.Fatal(err, w.Body.String())
	}
	w = request("GET", "/api/agent/sessions/native_session/events?after=1", "")
	if err = json.Unmarshal(w.Body.Bytes(), &events); err != nil || len(events) != 1 {
		t.Fatal(err, w.Body.String())
	}
}
