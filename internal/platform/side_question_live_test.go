package platform

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"baiz/internal/agent"
)

func TestSideQuestionStreamsPhasesTextAndTerminalSnapshot(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	first, finish := make(chan struct{}), make(chan struct{})
	rt.questionRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		if err := cb.Phase(spec.ThreadID, "requesting_model"); err != nil {
			return "", err
		}
		select {
		case <-first:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		if err := cb.Message(agent.MessageObservation{ThreadID: spec.ThreadID, ItemID: "answer", Text: "第一段"}); err != nil {
			return "", err
		}
		select {
		case <-finish:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		if err := cb.Message(agent.MessageObservation{ThreadID: spec.ThreadID, ItemID: "answer", Text: "第二段"}); err != nil {
			return "", err
		}
		return "第一段第二段", nil
	}
	q, err := rt.startSideQuestion(task.ID, "stream-question", "解释现有证据")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	rt.registerSideQuestions(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(server.URL + "/api/tasks/" + task.ID + "/side-questions/" + q.ID + "?stream=1")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal("not a live stream")
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	read := func(match func(SideQuestion) bool) SideQuestion {
		t.Helper()
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var row SideQuestion
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &row); err != nil {
				t.Fatal(err)
			}
			if match(row) {
				return row
			}
		}
		t.Fatal("stream ended before expected snapshot", scanner.Err())
		return SideQuestion{}
	}
	waiting := read(func(q SideQuestion) bool { return q.Phase == "waiting_model" })
	close(first)
	partial := read(func(q SideQuestion) bool { return q.Answer == "第一段" })
	if partial.Status != "running" || partial.Phase != "answering" || partial.Revision <= waiting.Revision {
		t.Fatal(partial)
	}
	close(finish)
	last := read(func(q SideQuestion) bool { return q.Status == "completed" })
	if last.Answer != "第一段第二段" || last.Phase != "completed" || last.EndedAt == "" || last.Revision <= partial.Revision {
		t.Fatal(last)
	}
	other := runtimeTask(t, s, testProject(t, s))
	wrong, err := client.Get(server.URL + "/api/tasks/" + other.ID + "/side-questions/" + q.ID + "?stream=1")
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.Body.Close()
	if wrong.StatusCode != 404 || strings.Contains(wrong.Header.Get("Content-Type"), "event-stream") {
		t.Fatal("cross-task stream admitted", wrong.StatusCode)
	}
}

func TestSideQuestionLiveConnectionClosesOnClientDisconnect(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	rt.questionRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	q, err := rt.startSideQuestion(task.ID, "disconnect-question", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	mux := http.NewServeMux()
	rt.registerSideQuestions(mux)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(done); mux.ServeHTTP(w, r) }))
	defer server.Close()
	response, err := http.Get(server.URL + "/api/tasks/" + task.ID + "/side-questions/" + q.ID + "?stream=1")
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(response.Body)
	if _, err = reader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream watcher leaked")
	}
}

func TestSideQuestionNewResponseReplacesRejectedDraftAndCancelKeepsPartial(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	rt.questionRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		if err := cb.Message(agent.MessageObservation{ThreadID: spec.ThreadID, ItemID: "rejected", Text: "旧响应草稿"}); err != nil {
			return "", err
		}
		if err := cb.Event("self_correction", "fixture"); err != nil {
			return "", err
		}
		if err := cb.Message(agent.MessageObservation{ThreadID: spec.ThreadID, ItemID: "corrected", Text: "新响应"}); err != nil {
			return "", err
		}
		return "新响应", nil
	}
	q, err := rt.startSideQuestion(task.ID, "replace-question", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	rt.auxWG.Wait()
	saved, err := s.sideQuestion(task.ID, q.ID)
	if err != nil || saved.Answer != "新响应" || saved.AnswerMessageID != "corrected" {
		t.Fatal(saved, err)
	}
	ready := make(chan struct{})
	rt.questionRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		cb.Message(agent.MessageObservation{Text: "已接收的完整部分"})
		close(ready)
		<-ctx.Done()
		return "短", io.EOF
	}
	q, err = rt.startSideQuestion(task.ID, "cancel-live-question", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	<-ready
	mux := http.NewServeMux()
	rt.registerSideQuestions(mux)
	response := httptest.NewRecorder()
	request := httptest.NewRequest("POST", "/api/tasks/"+task.ID+"/side-questions/"+q.ID+"/cancel", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(response, request)
	if response.Code != 202 {
		t.Fatal(response.Body.String())
	}
	rt.auxWG.Wait()
	saved, err = s.sideQuestion(task.ID, q.ID)
	if err != nil || saved.Status != "interrupted" || saved.Phase != "stopped" || saved.Answer != "已接收的完整部分" {
		t.Fatal("partial or stop reason lost", saved, err)
	}
}

func TestSideQuestionFollowupKeepsInterruptedConversationWithoutInventingCompletion(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	q := SideQuestion{ID: "old-partial", TaskID: task.ID, ProjectID: task.ProjectID, Question: "上一条具体问题", Answer: "仍待核对的部分回答", Status: "interrupted", StartedAt: now()}
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "side_question", q.ID, q) }); err != nil {
		t.Fatal(err)
	}
	rt.questionRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		raw, _ := json.Marshal(spec.Snapshot)
		if !strings.Contains(string(raw), q.Question) || !strings.Contains(string(raw), q.Answer) || !strings.Contains(string(raw), "并非完整结论") {
			t.Error("interrupted chat context lost or treated as final")
		}
		return "依据已保留部分继续解释", nil
	}
	if _, err := rt.startSideQuestion(task.ID, "continue-partial", "接着上一条解释"); err != nil {
		t.Fatal(err)
	}
	rt.auxWG.Wait()
}
