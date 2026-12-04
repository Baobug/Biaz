package platform

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"baiz/internal/traffic"
)

func TestAPIDiscoveryWithoutEntry(t *testing.T) {
	store := testStore(t)
	project := executionProject(t, store, testProject(t, store))
	options := TaskOptions{Mode: "native", AutoValidation: true, Runtime: ExecutionSelection{Network: true}}
	if _, err := store.CreateTaskWithOptions(project.ID, "发现", "backend", "", "接口清单", options); err == nil {
		t.Fatal("missing APK accepted")
	}
	options.SampleID = sampleInputFixture(t, store, "inventory-apk").ID
	task, err := store.CreateTaskWithOptions(project.ID, "发现", "backend", "", "接口清单", options)
	if err != nil {
		t.Fatal(err)
	}
	if task.Discovery == nil || task.Discovery.Status != discoveryIdle || task.Login != nil || task.Validation != nil || task.HTTPSMode != "opaque" {
		t.Fatal("unexpected discovery configuration")
	}
	if _, err := store.Action(task.ID, "start"); err == nil {
		t.Fatal("active task started")
	}
	mutateTask(t, store, task.ID, func(task *Task) { task.Discovery.RunID = "test-run"; task.Discovery.Status = discoveryObserving })
	exchange := traffic.Exchange{Source: "device", Scheme: "http", URL: "http://example.test/orders?token=secret", Method: "GET", State: "completed", Request: traffic.Message{Protocol: "HTTP/1.1"}}
	for _, run := range []string{"old", "test-run", "test-run"} {
		if err := store.observeAPI(task.ID, run, exchange); err != nil {
			t.Fatal(err)
		}
	}
	exchange.Source = "device_hook"
	if _, ok := apiCandidate(exchange); ok {
		t.Fatal("hook accepted")
	}
	exchange.Source = "device"
	exchange.URL = "https://example.test:443/private"
	exchange.Method = "CONNECT"
	exchange.State = "opaque"
	if err := store.observeAPI(task.ID, "test-run", exchange); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	items := loaded.Discovery.Candidates
	if len(items) != 2 || items[0].Path != "/orders" || items[0].Method != "GET" || items[1].Path != "" || items[1].Origin != "https://example.test:443" {
		t.Fatal(items)
	}
	rt := NewRuntimeIntegration(store, "fake")
	defer rt.Close()
	mux := http.NewServeMux()
	rt.registerLoginRoutes(mux)
	rt.registerDiscoveryRoutes(mux)
	path := "/api/tasks/" + task.ID
	if w := call(mux, "POST", path+"/discovery/select", `{"origin":"https://unseen.test"}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := call(mux, "POST", path+"/discovery/select", `{"origin":"https://example.test:443"}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := call(mux, "POST", path+"/login/prepare", `{}`); w.Code != 409 {
		t.Fatal(w.Code)
	}
}

func TestAPIDiscoveryStopReleasesDeviceSession(t *testing.T) {
	store := testStore(t)
	project := executionProject(t, store, testProject(t, store))
	sample := sampleInputFixture(t, store, "stop-apk")
	task, err := store.CreateTaskWithOptions(project.ID, "停止采集", "backend", "", "采集元数据", TaskOptions{Mode: "native", SampleID: sample.ID, Runtime: ExecutionSelection{Network: true}})
	if err != nil {
		t.Fatal(err)
	}
	mutateTask(t, store, task.ID, func(task *Task) { task.Discovery.Status = discoveryPreparing; task.Discovery.RunID = "held-run" })
	rt := NewRuntimeIntegration(store)
	defer rt.Close()
	ctx, cancel := context.WithCancel(context.Background())
	session := &taskDeviceSession{rt: rt, task: task, run: RuntimeRun{ID: "held-run"}, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	rt.deviceSessions = map[string]*taskDeviceSession{task.ID: session}
	go func() { <-ctx.Done(); session.finish() }()
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	path := "/api/tasks/" + task.ID
	for _, route := range []string{"/discovery/start", "/login/confirm"} {
		if response := call(mux, "POST", path+route, `{}`); response.Code != 409 {
			t.Fatalf("%s: %d", route, response.Code)
		}
	}
	if _, err = store.SetTaskDevice(task.ID, task.DeviceSerial); err == nil {
		t.Fatal("device change accepted while observing")
	}
	if response := call(mux, "POST", path+"/discovery/stop", `{}`); response.Code != 200 {
		t.Fatalf("%d: %s", response.Code, response.Body)
	}
	if rt.deviceSession(task.ID) != nil {
		t.Fatal("device session remained registered")
	}
	if err = store.observeAPI(task.ID, "held-run", traffic.Exchange{Source: "device", Method: "CONNECT", URL: "https://stale.example.test", State: "opaque"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Task(task.ID)
	if err != nil || loaded.Login != nil || loaded.Discovery.Status != discoveryCompleted || len(loaded.Discovery.Candidates) != 0 {
		t.Fatalf("unexpected completed task: %+v, %v", loaded.Discovery, err)
	}
	if response := call(mux, "POST", path+"/discovery/start", `{}`); response.Code != 202 {
		t.Fatalf("%d: %s", response.Code, response.Body)
	}
	if session := rt.deviceSession(task.ID); session != nil {
		select {
		case <-session.done:
		case <-time.After(5 * time.Second):
			t.Fatal("failed preparation did not finish")
		}
	}
	loaded, err = store.Task(task.ID)
	if err != nil || loaded.Login != nil || loaded.Discovery.Status != "failed" || loaded.Discovery.RunID == "held-run" || !strings.Contains(loaded.Discovery.Error, "不可用") {
		t.Fatalf("unexpected failed task: %+v, %v", loaded.Discovery, err)
	}
}

func TestAPIDiscoveryRecoversLegacyAndCurrentTasks(t *testing.T) {
	store := testStore(t)
	project := executionProject(t, store, testProject(t, store))
	sample := sampleInputFixture(t, store, "recover-apk")
	rt := NewRuntimeIntegration(store)
	defer rt.Close()
	for _, scenario := range []struct{ name, legacy, status, want string }{{"legacy active", "awaiting_login", "", "interrupted"}, {"legacy complete", "ready", "", discoveryCompleted}, {"current active", "", discoveryStopping, "interrupted"}} {
		t.Run(scenario.name, func(t *testing.T) {
			task, err := store.CreateTaskWithOptions(project.ID, "恢复采集", "backend", "", "采集元数据", TaskOptions{Mode: "native", SampleID: sample.ID, Runtime: ExecutionSelection{Network: true}})
			if err != nil {
				t.Fatal(err)
			}
			mutateTask(t, store, task.ID, func(task *Task) {
				task.Discovery.Status = scenario.status
				task.Discovery.Candidates = []APICandidate{{Origin: "https://example.test"}}
				task.Discovery.Selected = task.Discovery.Candidates[0].Origin
				if scenario.legacy != "" {
					task.Login = &TaskLoginPreparation{Mode: "discovery", Status: scenario.legacy, RunID: "prior-run"}
				} else {
					task.Discovery.RunID = "prior-run"
				}
			})
			rt.recoverLoginPreparations()
			rt.recoverAPIDiscoveries()
			rt.recoverAPIDiscoveries()
			if err = store.transaction(func(tx *sql.Tx) error { task, err = get[Task](tx, "task", task.ID); return err }); err != nil {
				t.Fatal(err)
			}
			if task.Login != nil || task.Discovery.Status != scenario.want || task.Discovery.RunID != "prior-run" || task.Discovery.Selected != "https://example.test" || len(task.Discovery.Candidates) != 1 {
				t.Fatalf("unexpected recovered task: %+v", task.Discovery)
			}
			var recoveryEvents int
			for _, entry := range task.Events {
				if strings.Contains(entry.Message, "服务重启中断了接口采集") {
					recoveryEvents++
				}
			}
			if scenario.want == "interrupted" && (recoveryEvents != 1 || task.Discovery.Error == "") {
				t.Fatalf("recovery event not persisted exactly once: %d", recoveryEvents)
			}
		})
	}
}
