package platform

import (
	"database/sql"
	"testing"
	"time"
)

func TestGoalUIEvidencePathsAndAttribution(t *testing.T) {
	const app = "com.baiz.business"
	const browser = "com.android.chrome"
	const url = "http://127.0.0.1:12345/probe/case/delivery"
	created := time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		delivery bool
		change   func(*Task, *uiAction, *ProbeRecord, *ProbeEvent)
		noEvent  bool
		want     int
	}{
		{name: "task app interaction", want: 1},
		{name: "controlled browser interaction", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.TargetPackage = browser }, want: 1},
		{name: "system picker is not business interaction", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) {
			a.TargetPackage = "com.android.intentresolver"
		}},
		{name: "internal picker is not business interaction", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) {
			a.TargetPackage = "com.android.internal.app"
		}},
		{name: "unrelated app is not interaction", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.TargetPackage = "com.example.unrelated" }},
		{name: "actual pre-action package is a picker", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) {
			a.BeforePackage = "com.android.intentresolver"
		}},
		{name: "legacy interaction has no package", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.TargetPackage = "" }, want: 1},
		{name: "interaction requires before snapshot", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.BeforeID = "" }},
		{name: "interaction requires after snapshot", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.AfterID = "" }},
		{name: "uncertain interaction is not completed", change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.Status = "uncertain" }},
		{name: "sample package fallback", change: func(task *Task, _ *uiAction, _ *ProbeRecord, _ *ProbeEvent) {
			task.DeviceCapture = nil
			task.SampleIdentities = []TaskSampleIdentity{{}}
			task.SampleIdentities[0].Package = app
		}, want: 1},
		{name: "loaded delivery does not require tap or snapshots", delivery: true, want: 1},
		{name: "request proves delivery", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) { e.Kind = "page_request"; e.Status = "GET" }, want: 1},
		{name: "single custom page request without case id", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) { e.Kind = "page_request"; e.CaseID = "" }, want: 1},
		{name: "historical stopped probe remains evidence", delivery: true, change: func(_ *Task, _ *uiAction, p *ProbeRecord, _ *ProbeEvent) { p.Status = "stopped" }, want: 1},
		{name: "legacy delivery has no package", delivery: true, change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.TargetPackage = "" }, want: 1},
		{name: "open url without any page evidence", delivery: true, noEvent: true},
		{name: "picker cannot deliver as browser", delivery: true, change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) {
			a.TargetPackage = "com.android.intentresolver"
		}},
		{name: "task app cannot impersonate browser delivery", delivery: true, change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.TargetPackage = app }},
		{name: "delivery has to be bound to probe", delivery: true, change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.ProbeID = "" }},
		{name: "delivery url must be exact case", delivery: true, change: func(_ *Task, a *uiAction, _ *ProbeRecord, _ *ProbeEvent) { a.URL += "?foreign=1" }},
		{name: "foreign probe task", delivery: true, change: func(_ *Task, _ *uiAction, p *ProbeRecord, _ *ProbeEvent) { p.TaskID = "foreign-task" }},
		{name: "foreign probe run", delivery: true, change: func(_ *Task, _ *uiAction, p *ProbeRecord, _ *ProbeEvent) { p.RunID = "foreign-run" }},
		{name: "foreign page task", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) { e.TaskID = "foreign-task" }},
		{name: "foreign page project", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) { e.ProjectID = "foreign-project" }},
		{name: "foreign page run", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) { e.RunID = "foreign-run" }},
		{name: "foreign page probe", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) { e.ProbeID = "foreign-probe" }},
		{name: "another page case does not prove delivery", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) { e.CaseID = "another-case" }},
		{name: "ambiguous multi-case raw request", delivery: true, change: func(_ *Task, _ *uiAction, p *ProbeRecord, e *ProbeEvent) {
			e.Kind = "page_request"
			e.CaseID = ""
			p.Cases = append(p.Cases, ProbeCase{ID: "another", URL: url + "/another"})
		}},
		{name: "client claim is not page observation", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) { e.Proof = "client_claim" }},
		{name: "old page request cannot confirm new delivery", delivery: true, change: func(_ *Task, _ *uiAction, _ *ProbeRecord, e *ProbeEvent) {
			e.CreatedAt = created.Add(-time.Second).Format(time.RFC3339Nano)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			task := Task{ID: "ui-goal-task", ProjectID: "ui-goal-project", DeviceCapture: &DeviceCaptureState{Package: app}}
			a := uiAction{ID: "ui-action", TaskID: task.ID, ProjectID: task.ProjectID, RunID: "ui-run", Action: "tap", Status: "completed", TargetPackage: app, BeforeID: "before", AfterID: "after", CreatedAt: created.Format(time.RFC3339Nano)}
			p := ProbeRecord{ID: "ui-probe", TaskID: task.ID, ProjectID: task.ProjectID, RunID: a.RunID, Status: "running", URL: url + "/page", Cases: []ProbeCase{{ID: "delivery", URL: url}}}
			e := ProbeEvent{ID: "ui-page", TaskID: task.ID, ProjectID: task.ProjectID, RunID: a.RunID, ProbeID: p.ID, CaseID: "delivery", Kind: "page_loaded", Status: "loaded", Proof: "server_observed", CreatedAt: created.Add(time.Second).Format(time.RFC3339Nano)}
			if tc.delivery {
				a.Action = "open_url"
				a.TargetPackage = browser
				a.ProbeID = p.ID
				a.URL = url
				a.BeforeID = ""
				a.AfterID = ""
			}
			if tc.change != nil {
				tc.change(&task, &a, &p, &e)
			}
			if err := s.transaction(func(tx *sql.Tx) error {
				if err := save(tx, "device_ui_action", a.ID, a); err != nil {
					return err
				}
				if err := save(tx, "probe_server", p.ID, p); err != nil {
					return err
				}
				if !tc.noEvent {
					return save(tx, "probe_event", e.ID, e)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.transaction(func(tx *sql.Tx) error {
				count, err := goalUIActionsTx(tx, task)
				if err == nil && count != tc.want {
					t.Errorf("UI count=%d want=%d", count, tc.want)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGoalAchievedThroughObservedOpenURLDelivery(t *testing.T) {
	for _, observed := range []bool{false, true} {
		t.Run(map[bool]string{false: "not-loaded", true: "loaded"}[observed], func(t *testing.T) {
			h := newHostFixture(t)
			task, queue := h.t, h.q
			created := time.Now().UTC()
			url := "http://127.0.0.1:12345/probe/case/delivery"
			p := ProbeRecord{ID: "delivery-probe", TaskID: task.ID, ProjectID: task.ProjectID, RunID: h.run.ID, URL: url + "/page", Cases: []ProbeCase{{ID: "delivery", URL: url}}}
			a := uiAction{ID: "delivery-ui", TaskID: task.ID, ProjectID: task.ProjectID, RunID: h.run.ID, Action: "open_url", Status: "completed", TargetPackage: "com.android.chrome", ProbeID: p.ID, URL: url, CreatedAt: created.Format(time.RFC3339Nano)}
			if err := h.rt.store.transaction(func(tx *sql.Tx) error {
				if err := save(tx, "probe_server", p.ID, p); err != nil {
					return err
				}
				if err := save(tx, "device_ui_action", a.ID, a); err != nil {
					return err
				}
				if observed {
					return save(tx, "probe_event", "delivery-loaded", ProbeEvent{ID: "delivery-loaded", TaskID: task.ID, ProjectID: task.ProjectID, RunID: h.run.ID, ProbeID: p.ID, CaseID: "delivery", Kind: "page_loaded", Proof: "server_observed", CreatedAt: created.Add(time.Millisecond).Format(time.RFC3339Nano)})
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "核对实际投递", Criteria: []GoalCriterion{{Requirement: "投递已实际到达", Status: "met", Detail: "宿主页面记录", EvidenceIDs: []string{"command-fixture"}, Kind: "delivery", Outcome: "observed", ImpactCategory: "none"}}}
			if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &queue, h.run, &review, "performed") }); err != nil {
				t.Fatal(err)
			}
			if (task.GoalReview.Status == "achieved") != observed {
				t.Fatal(task.Status, task.GoalReview.Summary)
			}
			if len(task.Findings) != 0 {
				t.Fatal("delivery alone was promoted to a finding")
			}
		})
	}
}
