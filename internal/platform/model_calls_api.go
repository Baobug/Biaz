package platform

import (
	"baiz/internal/storage"
	"net/http"
	"path/filepath"
	"strconv"
)

func (rt *RuntimeIntegration) registerModelCalls(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/{id}/model-calls", func(w http.ResponseWriter, r *http.Request) {
		if _, e := rt.store.Task(r.PathValue("id")); e != nil {
			respond(w, 404, nil, e)
			return
		}
		db, e := storage.Open(filepath.Join(rt.store.Root, "agent.sqlite"))
		if e != nil {
			respond(w, 500, nil, e)
			return
		}
		defer db.Close()
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = 30
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		calls, e := db.ModelCalls(r.PathValue("id"), r.URL.Query().Get("session_id"), limit, offset)
		respond(w, 200, calls, e)
	})
	mux.HandleFunc("GET /api/tasks/{id}/model-calls/{call}", func(w http.ResponseWriter, r *http.Request) {
		if _, e := rt.store.Task(r.PathValue("id")); e != nil {
			respond(w, 404, nil, e)
			return
		}
		db, e := storage.Open(filepath.Join(rt.store.Root, "agent.sqlite"))
		if e != nil {
			respond(w, 500, nil, e)
			return
		}
		defer db.Close()
		call, e := db.ModelCall(r.PathValue("call"))
		if e != nil || call.TaskID != r.PathValue("id") {
			respond(w, 404, nil, errNotFound)
			return
		}
		respond(w, 200, call, nil)
	})
}
