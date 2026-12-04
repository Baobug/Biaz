package platform

import (
	"context"
	"net/http"
	"testing"
)

// A held fake session exercises human confirmation/cancellation without any ADB
// or application traffic. APK installation itself is covered by Lab tests.
func fakeAwaitingLogin(t *testing.T, rt *RuntimeIntegration, task Task, status string) *taskDeviceSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	session := &taskDeviceSession{rt: rt, task: task, run: RuntimeRun{ID: "login-test"}, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	mutateTask(t, rt.store, task.ID, func(t *Task) {
		t.Login = &TaskLoginPreparation{Mode: "install", Status: status, RunID: "login-test", SessionState: "not_provided", CredentialIDs: []string{}}
	})
	rt.deviceSessionMu.Lock()
	if rt.deviceSessions == nil {
		rt.deviceSessions = map[string]*taskDeviceSession{}
	}
	rt.deviceSessions[task.ID] = session
	rt.deviceSessionMu.Unlock()
	go func() { <-ctx.Done(); session.finish() }()
	return session
}

func TestHumanLoginConfirmAndCancelLifecycle(t *testing.T) {
	for _, mode := range []string{"confirm", "skip"} {
		t.Run(mode, func(t *testing.T) {
			s := testStore(t)
			task := runtimeTask(t, s, testProject(t, s))
			rt := NewRuntimeIntegration(s, "fake")
			defer rt.Close()
			mux := http.NewServeMux()
			rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
			session := fakeAwaitingLogin(t, rt, task, "awaiting_login")
			path := "/api/tasks/" + task.ID + "/login/confirm"
			body := "{}"
			if mode == "skip" {
				path = "/api/tasks/" + task.ID + "/login"
				body = `{"mode":"skip"}`
			}
			w := call(mux, "POST", path, body)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			select {
			case <-session.done:
			default:
				t.Fatal("login session leaked")
			}
			after, _ := s.Task(task.ID)
			if mode == "confirm" && (after.Login.Status != "ready" || after.Login.SessionState != "user_confirmed") {
				t.Fatal(after.Login)
			}
			if mode == "skip" && (after.Login.Mode != "skip" || after.Login.SessionState != "not_provided") {
				t.Fatal(after.Login)
			}
			if _, err := s.Action(task.ID, "start"); err != nil {
				t.Fatal("ready/explicitly skipped task cannot start", err)
			}
		})
	}
}

func TestCannotConfirmBeforeAppPreparedAndRestartDoesNotAssumeLogin(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	session := fakeAwaitingLogin(t, rt, task, "preparing")
	if w := call(mux, "POST", "/api/tasks/"+task.ID+"/login/confirm", "{}"); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-session.done:
		t.Fatal("invalid confirm canceled preparation")
	default:
	}
	rt.stopDeviceSession(task.ID)
	rt.recoverLoginPreparations()
	after, _ := s.Task(task.ID)
	if after.Login.Status != "interrupted" || after.Login.SessionState != "not_provided" {
		t.Fatal("restart fabricated a login", after.Login)
	}
}
