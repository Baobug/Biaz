package platform

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

func (s *Store) sideQuestion(taskID, questionID string) (SideQuestion, error) {
	var question SideQuestion
	err := s.transaction(func(tx *sql.Tx) error {
		task, err := get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		question, err = get[SideQuestion](tx, "side_question", questionID)
		if err == nil && (question.TaskID != task.ID || question.ProjectID != task.ProjectID) {
			return errNotFound
		}
		return err
	})
	return question, err
}

// SQLite remains the source of truth. Each connection watches only its active
// answer, not the full chat history, and releases its ticker when disconnected.
func (rt *RuntimeIntegration) handleSideQuestionLive(w http.ResponseWriter, r *http.Request) {
	read := func() (SideQuestion, error) { return rt.store.sideQuestion(r.PathValue("id"), r.PathValue("question")) }
	question, err := read()
	if err != nil || r.URL.Query().Get("stream") != "1" {
		respond(w, 200, question, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		respond(w, 503, nil, bad("当前连接不支持实时更新"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	var previous []byte
	send := func(q SideQuestion) error {
		raw, e := json.Marshal(q)
		if e != nil {
			return e
		}
		if bytes.Equal(raw, previous) {
			return nil
		}
		_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, e = fmt.Fprintf(w, "event: question\ndata: %s\n\n", raw); e != nil {
			return e
		}
		flusher.Flush()
		previous = raw
		return nil
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		if err = send(question); err != nil {
			return
		}
		if question.Status != "running" {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err = fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-tick.C:
			question, err = read()
			if err != nil {
				return
			}
		}
	}
}
