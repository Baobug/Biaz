package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"baiz/internal/device"
)

type blockingSDKRunner struct{ started chan struct{} }

func (b *blockingSDKRunner) RunSDK(ctx context.Context, _ string, _ []string, _ []string, _ string, w io.Writer) error {
	close(b.started)
	_, _ = io.WriteString(w, "fake pending download")
	<-ctx.Done()
	return ctx.Err()
}
func sdkRouteSetup(t *testing.T) (*DeviceIntegration, *Store, *blockingSDKRunner) {
	t.Helper()
	s := testStore(t)
	root := t.TempDir()
	tools := []string{"cmdline-tools/latest/bin/sdkmanager", "cmdline-tools/latest/bin/avdmanager", "jdk/bin/java"}
	if runtime.GOOS == "windows" {
		tools = []string{"cmdline-tools/latest/bin/sdkmanager.bat", "cmdline-tools/latest/bin/avdmanager.bat", "jdk/bin/java.exe"}
	}
	for _, p := range tools {
		path := filepath.Join(root, p)
		_ = os.MkdirAll(filepath.Dir(path), 0755)
		_ = os.WriteFile(path, []byte("fake"), 0755)
	}
	runner := &blockingSDKRunner{started: make(chan struct{})}
	d, e := NewDeviceIntegration(s, "fake-adb", "fake-emulator", device.Options{SDKRoot: root, JavaHome: filepath.Join(root, "jdk"), SDKRunner: runner})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { d.Close() })
	return d, s, runner
}
func TestSDKRoutesConsentSerializationCancelAndPersistence(t *testing.T) {
	d, s, runner := sdkRouteSetup(t)
	h, e := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: d})
	if e != nil {
		t.Fatal(e)
	}
	if r := call(h, "POST", "/api/devices/android-sdk/jobs", `{"action":"install_tools"}`); r.Code != 400 {
		t.Fatal(r.Code, r.Body)
	}
	r := call(h, "POST", "/api/devices/android-sdk/jobs", `{"action":"install_tools","accept_licenses":true}`)
	if r.Code != 202 {
		t.Fatal(r.Code, r.Body)
	}
	var job SDKJob
	_ = json.Unmarshal(r.Body.Bytes(), &job)
	select {
	case <-runner.started:
	case <-time.After(time.Second):
		t.Fatal("job did not start")
	}
	if r = call(h, "POST", "/api/devices/android-sdk/jobs", `{"action":"install_tools","accept_licenses":true}`); r.Code != 409 {
		t.Fatal(r.Code, r.Body)
	}
	if r = call(h, "POST", "/api/devices/android-sdk/jobs/unknown/cancel", `{}`); r.Code != 409 {
		t.Fatal(r.Code)
	}
	if r = call(h, "POST", "/api/devices/android-sdk/jobs/"+job.ID+"/cancel", `{}`); r.Code != 202 {
		t.Fatal(r.Code, r.Body)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		jobs, e := d.sdkJobs()
		if e != nil {
			t.Fatal(e)
		}
		if len(jobs) > 0 && jobs[0].Status == "cancelled" {
			job = jobs[0]
			break
		}
		time.Sleep(time.Millisecond)
	}
	if job.Status != "cancelled" {
		t.Fatal("cancelled result not persisted", job)
	}
	if r = call(h, "GET", "/api/devices/android-sdk", ""); r.Code != 200 || !strings.Contains(r.Body.String(), job.ID) {
		t.Fatal(r.Code, r.Body)
	}
	if r = call(h, "GET", "/api/devices/android-sdk/images?remote=bad", ""); r.Code != 400 {
		t.Fatal(r.Code, r.Body)
	}
}
func TestSDKRestartMarksPendingJobInterrupted(t *testing.T) {
	s := testStore(t)
	job := SDKJob{ID: "interrupted-test", Status: "running", CreatedAt: now(), UpdatedAt: now()}
	if e := s.transaction(func(tx *sql.Tx) error { return save(tx, "device_sdk_job", job.ID, job) }); e != nil {
		t.Fatal(e)
	}
	d, e := NewDeviceIntegration(s, "", "")
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	jobs, e := d.sdkJobs()
	if e != nil || len(jobs) != 1 || jobs[0].Status != "interrupted" {
		t.Fatal(jobs, e)
	}
}
func TestSDKCloseWaitsForCancelledInstaller(t *testing.T) {
	d, _, runner := sdkRouteSetup(t)
	_, e := d.startSDKJob(device.SDKOperation{Action: "install_tools", AcceptLicenses: true})
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-runner.started:
	case <-time.After(time.Second):
		t.Fatal("job did not start")
	}
	if e = d.Close(); e != nil {
		t.Fatal(e)
	}
	jobs, e := d.sdkJobs()
	if e != nil || len(jobs) != 1 || jobs[0].Status != "cancelled" {
		t.Fatal(jobs, e)
	}
	if _, e = d.startSDKJob(device.SDKOperation{Action: "install_tools", AcceptLicenses: true}); e == nil {
		t.Fatal("closed integration accepted installer")
	}
}
