package platform

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"baiz/internal/traffic"
)

func TestLoginRuntimeDoesNotWaitForDebuggerResources(t *testing.T) {
	rt, _, serial := baselineFixture(t)
	task := runtimeTask(t, rt.store, testProject(t, rt.store))
	lab, err := rt.devices.manager.AcquireLab(context.Background(), serial)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	rt.fridaClient = &http.Client{Transport: environmentTransport(func(*http.Request) (*http.Response, error) {
		t.Error("login must not request Frida resources")
		return nil, fmt.Errorf("synthetic offline resource")
	})}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d := &runtimeDevice{rt: rt, t: task, lab: lab, ctx: ctx, cancel: cancel, loginOnly: true, lastHeartbeat: time.Now(), state: DeviceCaptureState{Purpose: "login", Status: "ready", Preparation: "preparing"}}
	if err := d.prepareRuntime(); err != nil {
		t.Fatal(err)
	}
	state := d.status()
	if state.Preparation != "ready" || state.UI != "ready" || state.Debugger != "not_requested" || state.Hook != "not_requested" || state.PreparationStage != "ready" || d.journal.Frida != nil || d.fridaArtifact != nil {
		t.Fatal("login incorrectly waited for or deployed dynamic debugging", state)
	}
	saved, _ := rt.store.Task(task.ID)
	if saved.DeviceCapture.Purpose != "login" || saved.DeviceCapture.Debugger != "not_requested" {
		t.Fatal("login phase was not persisted")
	}
}

func TestDeviceLeaseWaitIsVisibleAndCancelledWithItsSession(t *testing.T) {
	rt, _, serial := baselineFixture(t)
	task := runtimeTask(t, rt.store, testProject(t, rt.store))
	task.DeviceSerial, task.DeviceTraffic = serial, true
	lab, err := rt.devices.manager.AcquireLab(context.Background(), serial)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	d := rt.startDeviceForPurpose(context.Background(), task, QueueEntry{}, RuntimeRun{ID: "visible-login"}, &taskTraffic{}, true)
	if d == nil {
		t.Fatal("missing device preparation")
	}
	state := d.status()
	if state.PreparationStage != "device_lease" || state.PreparationStartedAt == "" || state.Purpose != "login" {
		t.Fatal("waiting was invisible", state)
	}
	d.Close()
	if d.status().PreparationEndedAt == "" {
		t.Fatal("cancelled preparation had no end time")
	}
	saved, _ := rt.store.Task(task.ID)
	found := false
	for _, event := range saved.Events {
		found = found || strings.Contains(event.Message, "阶段 device_lease")
	}
	if !found {
		t.Fatal("preparation stage absent from event history")
	}
}

func TestHTTPSStartupHoldsDoNotBecomePersistentHandshakeFailures(t *testing.T) {
	state := HTTPSState{Trust: "checking", Decryption: "pending"}
	pending := traffic.Exchange{State: "decryption_pending", Error: "synthetic trust check pending"}
	for i := 0; i < 3; i++ {
		state.observeExchange(pending)
	}
	if state.PreparationBlocked != 3 || state.Failures != 0 || state.Decryption != "blocked" {
		t.Fatal(state)
	}
	state.Trust, state.Decryption = "verified", "awaiting_app"
	state.observeExchange(traffic.Exchange{Source: "device", Scheme: "https", Method: "GET", State: "completed", Status: 200, Request: traffic.Message{Protocol: "HTTP/1.1"}})
	state.observeExchange(pending) // Delayed persistence must not regress readiness.
	if state.Decrypted != 1 || state.Failures != 0 || state.PreparationBlocked != 4 || state.Decryption != "decrypted" || state.Error != "" {
		t.Fatal("startup history incorrectly marked successful decryption partial", state)
	}
	state.observeExchange(traffic.Exchange{State: "failed", Error: "TLS: synthetic certificate rejection"})
	state.observeExchange(traffic.Exchange{Source: "device", Scheme: "https", Method: "GET", State: "completed", Status: 200, Request: traffic.Message{Protocol: "HTTP/1.1"}})
	if state.Failures != 1 || state.Decryption != "partial" || state.Error != "TLS: synthetic certificate rejection" {
		t.Fatal("a real handshake failure was hidden", state)
	}
}

func TestFridaMetadataHasShortDeadlineAndPreservesFailureCause(t *testing.T) {
	rt := NewRuntimeIntegration(testStore(t))
	defer rt.Close()
	requests := 0
	rt.fridaClient = &http.Client{Transport: environmentTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		deadline, bounded := req.Context().Deadline()
		if !bounded || time.Until(deadline) > 9*time.Second {
			t.Error("metadata can block for the binary download timeout")
		}
		return nil, fmt.Errorf("synthetic network unavailable")
	})}
	_, err := rt.fridaBinary(context.Background(), "17.18.0", "arm64")
	if err == nil || !strings.Contains(err.Error(), "synthetic network unavailable") || !strings.Contains(err.Error(), "expanded_assets") || requests != 2 {
		t.Fatal("metadata failure lost its actual cause", err, requests)
	}
}
