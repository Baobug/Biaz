package platform

import (
	"baiz/internal/agent"
	"baiz/internal/appidentity"
	"baiz/internal/storage"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"time"
)

func (rt *RuntimeIntegration) registerNativeRuntime(mux *http.ServeMux) {
	open := func() (*storage.Runtime, error) { return storage.Open(filepath.Join(rt.store.Root, "agent.sqlite")) }
	mux.HandleFunc("GET /api/agent/sessions", func(w http.ResponseWriter, r *http.Request) {
		db, err := open()
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		defer db.Close()
		rows, err := db.ListForTask(r.URL.Query().Get("task_id"))
		respond(w, 200, rows, err)
	})
	mux.HandleFunc("GET /api/agent/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		db, err := open()
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		defer db.Close()
		state, err := db.Load(r.PathValue("id"))
		if errors.Is(err, sql.ErrNoRows) {
			err = errNotFound
		}
		respond(w, 200, state, err)
	})
	mux.HandleFunc("POST /api/agent/sessions/{id}/steer", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			CommandID string `json:"command_id"`
			Message   string `json:"message"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		if body.CommandID == "" || body.Message == "" || len(body.Message) > 32<<10 {
			respond(w, 400, nil, bad("需要command_id和不超过32KiB的message"))
			return
		}
		db, err := open()
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		defer db.Close()
		state, err := db.Load(r.PathValue("id"))
		if err != nil {
			respond(w, 404, nil, errNotFound)
			return
		}
		if state.Phase == "completed" || state.Phase == "failed" || state.Phase == "cancelled" {
			respond(w, 409, nil, &Error{409, "会话已结束，请从任务入口恢复执行"})
			return
		}
		err = db.Enqueue(body.CommandID, state.ID, body.Message)
		if errors.Is(err, storage.ErrInactive) {
			err = &Error{409, "会话已结束，请恢复任务后继续"}
		}
		if errors.Is(err, storage.ErrConflict) {
			err = &Error{409, "command_id已用于其他输入"}
		}
		respond(w, 202, map[string]any{"accepted": err == nil, "command_id": body.CommandID}, err)
	})
	mux.HandleFunc("POST /api/agent/sessions/{id}/reconcile", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			CallID      string `json:"call_id"`
			Observation string `json:"observation"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		if body.CallID == "" || body.Observation == "" || len(body.Observation) > 32768 {
			respond(w, 400, nil, bad("需要调用ID和核对后的观察"))
			return
		}
		db, err := open()
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		state, err := db.Load(r.PathValue("id"))
		db.Close()
		if err != nil {
			respond(w, 404, nil, errNotFound)
			return
		}
		task, err := rt.store.Task(state.TaskID)
		if err != nil {
			respond(w, 404, nil, err)
			return
		}
		root, err := rt.store.taskDirectory(task)
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		err = agent.Reconcile(filepath.Join(rt.store.Root, "agent.sqlite"), appidentity.AgentHome(root), state.ID, body.CallID, body.Observation)
		respond(w, 200, map[string]bool{"reconciled": err == nil}, err)
	})
	mux.HandleFunc("POST /api/agent/sessions/{id}/pause", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		db, err := open()
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		state, err := db.Load(r.PathValue("id"))
		db.Close()
		if err != nil {
			respond(w, 404, nil, errNotFound)
			return
		}
		if state.TaskID != "" {
			task, err := rt.store.Action(state.TaskID, "pause")
			respond(w, 200, task, err)
			return
		}
		ok := agent.Pause(filepath.Join(rt.store.Root, "agent.sqlite"), state.ID)
		reply(w, 200, map[string]bool{"requested": ok})
	})
	mux.HandleFunc("GET /api/agent/sessions/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		db, err := open()
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		defer db.Close()
		sid := r.PathValue("id")
		if _, err = db.Load(sid); err != nil {
			respond(w, 404, nil, errNotFound)
			return
		}
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		if v := r.Header.Get("Last-Event-ID"); v != "" {
			after, _ = strconv.ParseInt(v, 10, 64)
		}
		if r.URL.Query().Get("stream") != "1" {
			events, err := db.Events(sid, after)
			respond(w, 200, events, err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		controller := http.NewResponseController(w)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			events, err := db.Events(sid, after)
			if err != nil {
				return
			}
			for _, v := range events {
				data, err := json.Marshal(v)
				if err != nil {
					return
				}
				_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err = fmt.Fprintf(w, "id: %d\nevent: runtime\ndata: %s\n\n", v.ID, data); err != nil {
					return
				}
				after = v.ID
			}
			if len(events) == 0 {
				if _, err = fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
					return
				}
			}
			if err = controller.Flush(); err != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
			}
		}
	})
}
