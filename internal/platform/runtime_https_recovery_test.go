package platform

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"baiz/internal/device"
	"baiz/internal/traffic"
)

func TestTaskCAStaysPinnedUntilCaptureFinishes(t *testing.T) {
	rt, _, serial := baselineFixture(t)
	task := testTask(t, rt.store, testProject(t, rt.store), "backend")
	task.DeviceSerial, task.Runtime = serial, &RuntimeBundle{}
	if err := rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
		t.Fatal(err)
	}
	capture, err := rt.startTraffic(context.Background(), task, QueueEntry{Module: "backend"}, RuntimeRun{ID: "test-run"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { capture.proxy.Close() })
	pinned := capture.config.Authority
	mux := http.NewServeMux()
	rt.registerHTTPSRoutes(mux)
	checkDownload := func(want []byte) {
		t.Helper()
		result := httptest.NewRecorder()
		mux.ServeHTTP(result, httptest.NewRequest("GET", "/api/tasks/"+task.ID+"/https/ca", nil))
		if result.Code != http.StatusOK || !bytes.Equal(result.Body.Bytes(), want) {
			t.Fatal("CA download did not match the expected public certificate", result.Code)
		}
	}
	key := deviceAuthorityID(serial)
	due := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	replaceCA(t, rt.store, "device_ca", key, pinned, due)
	checkDownload(capture.proxy.CAPEM)
	var expiry string
	if err := rt.store.db.QueryRow("SELECT json_extract(body, '$.expires_at') FROM records WHERE kind='device_ca' AND id=?", key).Scan(&expiry); err != nil || expiry != due.Format(time.RFC3339) {
		t.Fatal("downloading for an active session changed the stored CA", expiry, err)
	}
	fresh, err := rt.store.deviceAuthority(serial)
	if err != nil || bytes.Equal(fresh.PEM(), pinned.PEM()) {
		t.Fatal("expected device CA rotation", err)
	}
	checkDownload(pinned.PEM())

	// A saved preflight for the active certificate must still match after storage rotates.
	preflight := taskHTTPSPreflight{TaskID: task.ID, Serial: serial, Fingerprint: pinned.Fingerprint(),
		State: HTTPSState{Fingerprint: pinned.Fingerprint(), Trust: "verified", Certificate: "device_managed"}}
	if err := rt.store.transaction(func(tx *sql.Tx) error {
		return save(tx, "task_https_preflight", "task_https_preflight:"+task.ID, preflight)
	}); err != nil {
		t.Fatal(err)
	}
	lab, err := rt.devices.manager.AcquireLab(context.Background(), serial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lab.Close)
	d := &runtimeDevice{rt: rt, t: task, capture: capture, lab: lab, ctx: context.Background(), relay: &traffic.DeviceRelay{}}
	if err := d.prepareHTTPS(); err != nil || !d.state.HTTPS.PreflightReused || d.state.HTTPS.Fingerprint != pinned.Fingerprint() {
		t.Fatal("HTTPS preparation changed the capture's certificate", d.state.HTTPS, err)
	}
	if err := capture.finish(); err != nil {
		t.Fatal(err)
	}
	checkDownload(fresh.PEM())
}

type httpsProbeRunner struct {
	broadcast func([]string) ([]byte, error)
}

func (r *httpsProbeRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	command := strings.Join(args[2:], " ")
	if command == "get-state" {
		return []byte("device"), nil
	}
	if command == "shell getprop ro.kernel.qemu" {
		return []byte("1"), nil
	}
	if strings.Contains(command, "TLS_CHECK") {
		return r.broadcast(args)
	}
	return nil, fmt.Errorf("unexpected TLS fixture command: %s", command)
}
func httpsRecoveryFixture(t *testing.T) (*runtimeDevice, *httpsProbeRunner) {
	t.Helper()
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	runner := &httpsProbeRunner{}
	integration, err := NewDeviceIntegration(s, "fake-adb", "", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	if err != nil {
		t.Fatal(err)
	}
	lab, err := integration.manager.AcquireLab(context.Background(), p.DeviceSerial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lab.Close)
	rt := NewRuntimeIntegration(s, "fake")
	t.Cleanup(rt.Close)
	return &runtimeDevice{rt: rt, t: task, lab: lab, ctx: context.Background(), run: RuntimeRun{ID: "tls-recovery"}, relay: &traffic.DeviceRelay{}, probe: &traffic.TrustProbe{Port: 32123}, tlsResults: make(chan tlsCheckResult, 1), vpnReady: true, lastHeartbeat: time.Now(), state: DeviceCaptureState{Status: "checking_tls", HTTPS: HTTPSState{Mode: "auto", Certificate: "device_managed", Trust: "pending"}}}, runner
}

func TestHTTPSUnansweredSessionCanRetryWithoutDeclaringTrust(t *testing.T) {
	d, r := httpsRecoveryFixture(t)
	calls := 0
	nonce := ""
	r.broadcast = func(args []string) ([]byte, error) {
		calls++
		current := args[len(args)-1]
		if current == "" || current == nonce {
			t.Fatal("challenge was reused")
		}
		nonce = current
		if calls == 1 {
			return []byte(`Broadcast completed: data="BAIZ2_INVALID"`), nil
		}
		d.tlsResults <- tlsCheckResult{Success: true, Detail: "standard TLS accepted current CA"}
		return nil, nil
	}
	d.verifyHTTPS()
	if calls != 2 || d.status().HTTPS.Trust != "verified" || !d.relay.MITM.Load() {
		t.Fatal(calls, d.status())
	}
}

func TestHTTPSMissingReplyRemainsUnconfirmedAndRejectionIsPreserved(t *testing.T) {
	d, r := httpsRecoveryFixture(t)
	r.broadcast = func([]string) ([]byte, error) { return nil, nil }
	result := d.checkHTTPSTrust(5 * time.Millisecond)
	if result.Success || !result.NoResponse {
		t.Fatal("silence was classified as verified or rejected", result)
	}
	calls := 0
	r.broadcast = func([]string) ([]byte, error) {
		calls++
		d.tlsResults <- tlsCheckResult{Success: false, Detail: "SSLHandshakeException"}
		return nil, nil
	}
	d.verifyHTTPS()
	if calls != 1 || d.status().HTTPS.Trust != "failed" || d.relay.MITM.Load() {
		t.Fatal("explicit rejection was waived", calls, d.status())
	}
	d.update(func(s *DeviceCaptureState) { s.HTTPS.Error = "later application TLS failure" })
	if !strings.Contains(capturePreparationError(d.status()), "SSLHandshakeException") {
		t.Fatal("preflight cause was overwritten", d.status())
	}
}

func TestHTTPSMissingControlRepliesCannotDeclareCertificateRejection(t *testing.T) {
	d, r := httpsRecoveryFixture(t)
	calls := 0
	r.broadcast = func([]string) ([]byte, error) { calls++; return nil, nil }
	d.verifyHTTPSWithTimeout(5 * time.Millisecond)
	state := d.status()
	if calls != 2 || state.HTTPS.Trust != "unconfirmed" || state.Status != "awaiting_certificate" || d.relay.MITM.Load() {
		t.Fatal(calls, state)
	}
	if !strings.Contains(state.HTTPS.TrustError, "尚未确认") {
		t.Fatal(state.HTTPS)
	}
}

func TestAndroidControlEventsSurviveSaturatedPacketQueue(t *testing.T) {
	home := detectJavaHome()
	if home == "" {
		t.Skip("JDK unavailable")
	}
	classes := t.TempDir()
	root := filepath.Join("..", "..")
	dispatcher := filepath.Join(root, "android-capture/src/com/baiz/capture/EventDispatcher.java")
	test := filepath.Join(root, "scripts/java-tests/com/baiz/capture/EventDispatcherTest.java")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, filepath.Join(home, "bin/javac"), "-d", classes, dispatcher, test).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := exec.CommandContext(ctx, filepath.Join(home, "bin/java"), "-cp", classes, "com.baiz.capture.EventDispatcherTest").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}
