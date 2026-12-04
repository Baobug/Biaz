package platform

import (
	"baiz/internal/agent"
	"baiz/internal/agent/contract"
	"baiz/internal/intelmcp"
	"baiz/internal/storage"
	"baiz/internal/traffic"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskPreflightSurvivesRoundsWithoutNewDeviceChecks(t *testing.T) {
	d, runner := httpsRecoveryFixture(t)
	calls := 0
	d.update(func(s *DeviceCaptureState) { s.HTTPS.Fingerprint = "fixture-ca" })
	runner.broadcast = func([]string) ([]byte, error) {
		calls++
		d.tlsResults <- tlsCheckResult{Success: true}
		return nil, nil
	}
	d.verifyHTTPS()
	d.verifyHTTPS()
	if calls != 1 {
		t.Fatal(calls)
	}
	next := &runtimeDevice{rt: d.rt, t: d.t, lab: d.lab, ctx: context.Background(), run: RuntimeRun{ID: "next-round"}, relay: &traffic.DeviceRelay{}, state: DeviceCaptureState{HTTPS: HTTPSState{Mode: "auto"}}}
	reused, err := next.reuseTaskPreflight("fixture-ca")
	if err != nil || !reused {
		t.Fatal(reused, err)
	}
	next.verifyHTTPS()
	if calls != 1 || !next.status().HTTPS.PreflightReused || next.status().HTTPS.Decrypted != 0 || !next.relay.MITM.Load() {
		t.Fatal("task preflight repeated or fabricated current observations", calls, next.status())
	}
	if value, err := d.rt.store.taskPreflight(d.t.ID, d.lab.Serial, "rotated-ca"); err != nil || value != nil {
		t.Fatal("stale CA identity reused")
	}
}
func TestFailedTaskPreflightIsRecheckedInsteadOfReused(t *testing.T) {
	d, runner := httpsRecoveryFixture(t)
	d.update(func(s *DeviceCaptureState) { s.HTTPS.Fingerprint = "fixture-ca" })
	runner.broadcast = func([]string) ([]byte, error) {
		d.tlsResults <- tlsCheckResult{Success: false, Detail: "SSLHandshakeException"}
		return nil, nil
	}
	d.verifyHTTPS()
	if d.status().HTTPS.Trust != "failed" {
		t.Fatal(d.status().HTTPS)
	}
	next := &runtimeDevice{rt: d.rt, t: d.t, lab: d.lab, ctx: context.Background(), run: RuntimeRun{ID: "next-round"}, relay: &traffic.DeviceRelay{}, state: DeviceCaptureState{HTTPS: HTTPSState{Mode: "auto"}}}
	if reused, err := next.reuseTaskPreflight("fixture-ca"); err != nil || reused {
		t.Fatal("a cached handshake failure was replayed instead of re-probed", reused, err)
	}
}

func TestProbeIdleReapingDoesNotDeadlockOrCountHistoricalServices(t *testing.T) {
	h := newHostFixture(t)
	for i := 0; i < 34; i++ {
		record, err := h.rt.startProbe(h.sess, probeStartInput{RequestID: fmt.Sprintf("cycle-%d", i), Bridges: []string{"fixtureBridge"}})
		if err != nil {
			t.Fatal(i, err)
		}
		h.rt.probeMu.Lock()
		p := h.rt.probes[record.ID]
		h.rt.probeMu.Unlock()
		p.Close()
	}
	record, err := h.rt.startProbe(h.sess, probeStartInput{RequestID: "old-idle", Bridges: []string{"fixtureBridge"}})
	if err != nil {
		t.Fatal(err)
	}
	h.rt.probeMu.Lock()
	p := h.rt.probes[record.ID]
	h.rt.probeMu.Unlock()
	p.mu.Lock()
	p.lastActivity = time.Now().Add(-16 * time.Minute)
	p.mu.Unlock()
	done := make(chan struct{})
	go func() { h.rt.reapIdleProbes(time.Now()); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("probe reaper deadlocked")
	}
	h.rt.probeMu.Lock()
	remaining := len(h.rt.probes)
	h.rt.probeMu.Unlock()
	if remaining != 0 {
		t.Fatal("idle resources retained")
	}
}
func TestTaskAgentCannotWriteIntelDirectly(t *testing.T) {
	h := newHostFixture(t)
	w := h.call(t, "/api/internal/intel/add", map[string]any{"type": "note", "value": "attempted bypass"})
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, name := range intelmcp.ToolNames() {
		if name == "intel_add" {
			t.Fatal("direct writer tool advertised")
		}
	}
}
func TestRecorderProcessesEncryptedObservationsExactlyOnce(t *testing.T) {
	h := recorderHostFixture(t)
	base := h.rt.recorderRun
	calls := 0
	h.rt.recorderRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		return base(ctx, spec, cb)
	}
	in := intelSubmitInput{RequestID: "intel-source-1", Observations: []IntelInput{{Type: "secret", Value: "fixture-original-credential", Source: "source.java:42"}}}
	a, err := h.rt.submitIntelObservations(h.ctx, h.sess, in)
	if err != nil || a.Status != "completed" || len(a.RecordIDs) != 1 {
		t.Fatal(a, err)
	}
	b, err := h.rt.submitIntelObservations(h.ctx, h.sess, in)
	if err != nil || calls != 1 || b.RecordIDs[0] != a.RecordIDs[0] {
		t.Fatal("duplicate submission re-executed", b, err, calls)
	}
	in.Observations[0].Value = "different"
	if _, err = h.rt.submitIntelObservations(h.ctx, h.sess, in); err == nil {
		t.Fatal("request_id reused for other observations")
	}
	err = h.rt.store.transaction(func(tx *sql.Tx) error {
		var raw []byte
		if e := tx.QueryRow("SELECT body FROM records WHERE id=?", a.ID).Scan(&raw); e != nil {
			return e
		}
		if strings.Contains(string(raw), "fixture-original-credential") {
			t.Fatal("raw secret in submission metadata")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
func TestRecorderRejectsMaskedOutputAndRestoresPendingJob(t *testing.T) {
	h := recorderHostFixture(t)
	valid := h.rt.recorderRun
	h.rt.recorderRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return `{"records":[{"type":"secret","value":"***","source":"fixture"}]}`, nil
	}
	in := intelSubmitInput{RequestID: "pending-secret", Observations: []IntelInput{{Type: "secret", Value: "original", Source: "fixture"}}}
	job, err := h.rt.submitIntelObservations(h.ctx, h.sess, in)
	if err == nil || job.Status != "pending" {
		t.Fatal(job, err)
	}
	items, _ := h.rt.store.TaskIntelligence(h.t.ProjectID, h.t.ID)
	if len(items) != 0 {
		t.Fatal("unvalidated recorder output reached catalog")
	}
	h.rt.recorderRun = valid
	if err = h.rt.drainIntelSubmissions(h.ctx, h.sess); err != nil {
		t.Fatal(err)
	}
	items, _ = h.rt.store.TaskIntelligence(h.t.ProjectID, h.t.ID)
	if len(items) != 1 || items[0].Value != "original" {
		t.Fatal(items)
	}
}
func TestRecorderUsesRealNativeModelWithoutToolCapabilities(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var input map[string]any
		json.NewDecoder(r.Body).Decode(&input)
		if tools, ok := input["tools"].([]any); ok && len(tools) != 0 {
			t.Error("recorder gained tools")
		}
		text := `{"records":[{"type":"note","value":"native observation","source":"fixture"}]}`
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}}}})
	}))
	defer model.Close()
	h := recorderHostFixtureWithModel(t, model.URL)
	h.rt.recorderRun = agent.Run
	job, err := h.rt.submitIntelObservations(h.ctx, h.sess, intelSubmitInput{RequestID: "real-native-recorder", Observations: []IntelInput{{Type: "note", Value: "native observation", Source: "fixture"}}})
	if err != nil || job.Status != "completed" || calls.Load() != 1 {
		t.Fatal(job, err, calls.Load())
	}
}

func TestRecorderReferenceApprovalPreservesLongRawValues(t *testing.T) {
	h := recorderHostFixture(t)
	h.rt.recorderRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return `{"record_indices":[0]}`, nil
	}
	value := strings.Repeat("原始值", 1000)
	job, err := h.rt.submitIntelObservations(h.ctx, h.sess, intelSubmitInput{RequestID: "reference-only", Observations: []IntelInput{{Type: "secret", Value: value, Source: "fixture"}}})
	if err != nil || len(job.RecordIDs) != 1 {
		t.Fatal(job, err)
	}
	items, _ := h.rt.store.TaskIntelligence(h.t.ProjectID, h.t.ID)
	if len(items) != 1 || items[0].Value != value {
		t.Fatal("recorder references lost raw value")
	}
}

func TestRecorderAcceptsExtraIndicesCoveringAllObservations(t *testing.T) {
	h := recorderHostFixture(t)
	h.rt.recorderRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return `{"record_indices":[0,1,2,3]}`, nil
	}
	in := intelSubmitInput{RequestID: "extra-index", Observations: []IntelInput{
		{Type: "note", Value: "a", Source: "fixture"},
		{Type: "note", Value: "b", Source: "fixture"},
		{Type: "note", Value: "c", Source: "fixture"},
	}}
	job, err := h.rt.submitIntelObservations(h.ctx, h.sess, in)
	if err != nil || job.Status != "completed" || len(job.RecordIDs) != 3 {
		t.Fatal(job, err)
	}
	items, _ := h.rt.store.TaskIntelligence(h.t.ProjectID, h.t.ID)
	seen := map[string]bool{}
	for _, item := range items {
		seen[item.Value] = true
	}
	if len(items) != 3 || !seen["a"] || !seen["b"] || !seen["c"] {
		t.Fatal("tolerated extra index changed the recorded facts", items)
	}
}

func TestRecorderRetriesIncompleteIndicesWithExactCount(t *testing.T) {
	h := recorderHostFixture(t)
	calls := 0
	var prompts []string
	h.rt.recorderRun = func(_ context.Context, spec agent.Spec, _ agent.Callbacks) (string, error) {
		calls++
		prompts = append(prompts, spec.Prompt)
		if calls == 1 {
			return `{"record_indices":[0,1]}`, nil
		}
		return `{"record_indices":[0,1,2]}`, nil
	}
	in := intelSubmitInput{RequestID: "retry-index", Observations: []IntelInput{
		{Type: "note", Value: "a", Source: "fixture"},
		{Type: "note", Value: "b", Source: "fixture"},
		{Type: "note", Value: "c", Source: "fixture"},
	}}
	job, err := h.rt.submitIntelObservations(h.ctx, h.sess, in)
	if err != nil || job.Status != "completed" || calls != 2 || len(job.RecordIDs) != 3 {
		t.Fatal(job, err, calls)
	}
	if !strings.Contains(prompts[1], "恰好 3 条观察") || !strings.Contains(prompts[1], "上次输出未通过宿主校验") || !strings.Contains(prompts[1], "[0,1,2]") {
		t.Fatal("retry prompt lacks the exact expected indices", prompts[1])
	}
	if _, raw, ok := strings.Cut(prompts[1], "\n"); !ok || !json.Valid([]byte(raw)) {
		t.Fatal("retry prompt moved the observations payload off the first newline")
	}
}

func TestRecorderKeepsPendingAfterRepeatedInvalidOutput(t *testing.T) {
	h := recorderHostFixture(t)
	calls := 0
	h.rt.recorderRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		calls++
		return `{"record_indices":[0]}`, nil
	}
	in := intelSubmitInput{RequestID: "still-pending", Observations: []IntelInput{
		{Type: "note", Value: "a", Source: "fixture"},
		{Type: "note", Value: "b", Source: "fixture"},
	}}
	job, err := h.rt.submitIntelObservations(h.ctx, h.sess, in)
	if err == nil || job.Status != "pending" || calls != intelRecorderTries {
		t.Fatal("recorder retry budget not enforced", job, err, calls)
	}
	if !strings.Contains(err.Error(), "不要更换 request_id") {
		t.Fatal("agent-facing error lacks request_id retry guidance", err)
	}
	if items, _ := h.rt.store.TaskIntelligence(h.t.ProjectID, h.t.ID); len(items) != 0 {
		t.Fatal("unvalidated output reached catalog", items)
	}
}

func TestDrainRetriesEveryPendingSubmission(t *testing.T) {
	h := recorderHostFixture(t)
	h.rt.recorderRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return `{"record_indices":[]}`, nil
	}
	bad, err := h.rt.submitIntelObservations(h.ctx, h.sess, intelSubmitInput{RequestID: "drain-bad", Observations: []IntelInput{{Type: "note", Value: "bad-value", Source: "fixture"}}})
	if err == nil || bad.Status != "pending" {
		t.Fatal(bad, err)
	}
	good, err := h.rt.submitIntelObservations(h.ctx, h.sess, intelSubmitInput{RequestID: "drain-good", Observations: []IntelInput{{Type: "note", Value: "good-value", Source: "fixture"}}})
	if err == nil || good.Status != "pending" {
		t.Fatal(good, err)
	}
	h.rt.recorderRun = func(_ context.Context, spec agent.Spec, _ agent.Callbacks) (string, error) {
		if strings.Contains(spec.Prompt, "bad-value") {
			return `{"record_indices":[]}`, nil
		}
		return `{"record_indices":[0]}`, nil
	}
	if err = h.rt.drainIntelSubmissions(h.ctx, h.sess); err == nil {
		t.Fatal("drain hid the still-failing submission")
	}
	status := func(id string) string {
		var current storedIntelSubmission
		if e := h.rt.store.transaction(func(tx *sql.Tx) error {
			var e error
			current, e = get[storedIntelSubmission](tx, "intel_submission", id)
			return e
		}); e != nil {
			t.Fatal(e)
		}
		return current.Status
	}
	if status(good.ID) != "completed" || status(bad.ID) != "pending" {
		t.Fatal("drain stopped at the first failing batch", status(good.ID), status(bad.ID))
	}
}

func TestCompletionRetriesPendingIntelBeforeFailing(t *testing.T) {
	h := recorderHostFixture(t)
	h.rt.recorderRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return `{"record_indices":[]}`, nil
	}
	in := intelSubmitInput{RequestID: "settle-pending", Observations: []IntelInput{{Type: "note", Value: "v", Source: "fixture"}}}
	job, err := h.rt.submitIntelObservations(h.ctx, h.sess, in)
	if err == nil || job.Status != "pending" {
		t.Fatal(job, err)
	}
	if err = h.rt.settlePendingIntel(h.ctx, nil, h.t.ID); err == nil || !strings.Contains(err.Error(), "仍有1批观察待处理") {
		t.Fatal("settle without a session must still report pending batches", err)
	}
	h.rt.recorderRun = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return `{"record_indices":[0]}`, nil
	}
	if err = h.rt.settlePendingIntel(h.ctx, h.sess, h.t.ID); err != nil {
		t.Fatal("completion gate did not retry the pending recorder batch", err)
	}
	if pending, _ := h.rt.pendingIntelSubmissions(h.t.ID); pending != 0 {
		t.Fatal("pending batches survived settlement", pending)
	}
}

func TestTaskDeletionRemovesRecorderPayloadsAndNativeSessions(t *testing.T) {
	s := testStore(t)
	task := testTask(t, s, testProject(t, s), "backend")
	var secretRef string
	if err := s.transaction(func(tx *sql.Tx) error {
		var e error
		secretRef, e = s.putRuntimeSecret(tx, "private observed material")
		if e != nil {
			return e
		}
		return save(tx, "intel_submission", "intel_submission-delete", storedIntelSubmission{intelSubmission: intelSubmission{ID: "intel_submission-delete", TaskID: task.ID, Status: "pending"}, PayloadRef: secretRef})
	}); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(filepath.Join(s.Root, "agent.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	state := contract.State{ID: "native-delete", TaskID: task.ID, Phase: "paused"}
	if err = db.Commit(&state, "test", nil); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Load(state.ID); err != sql.ErrNoRows {
		t.Fatal("deleted task runtime retained", err)
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		var n int
		if e := tx.QueryRow("SELECT count(*) FROM records WHERE id=?", secretRef).Scan(&n); e != nil {
			return e
		}
		if n != 0 {
			t.Fatal("encrypted submission payload retained")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestV21UpgradeUpdatesOnlyUntouchedTemplates(t *testing.T) {
	s := testStore(t)
	if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
		t.Fatal(err)
	}
	err := s.transaction(func(tx *sql.Tx) error {
		meta, err := get[defaultsMeta](tx, "runtime_meta", "runtime_meta:defaults")
		if err != nil {
			return err
		}
		for _, id := range []string{"server-lead", "client-lead"} {
			item, e := get[RuntimeItem](tx, "runtime_agents", "runtime_agents:"+id)
			if e != nil {
				return e
			}
			item.BuiltinVersion = 19
			item.Content = "previous shipped template"
			meta.Hashes["agents/"+id] = defaultItemHash(item)
			if id == "client-lead" {
				item.Content = "my customized template"
			} else {
				item.Enabled = false
			}
			if e = save(tx, "runtime_agents", "runtime_agents:"+id, item); e != nil {
				return e
			}
		}
		return save(tx, "runtime_meta", "runtime_meta:defaults", meta)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
		t.Fatal(err)
	}
	config, err := s.RuntimeConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range config["agents"] {
		if item.ID == "server-lead" && (item.BuiltinVersion != 36 || item.Enabled || !strings.Contains(item.Content, "v21 原值")) {
			t.Fatal("unchanged template not upgraded with disabled state preserved")
		}
		if item.ID == "client-lead" && (item.BuiltinVersion != 19 || item.Content != "my customized template") {
			t.Fatal("custom template overwritten")
		}
	}
}
