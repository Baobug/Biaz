package platform

import (
	"baiz/internal/device"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

type captureRunner struct{ base routeDeviceRunner }

func (f *captureRunner) Run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	switch {
	case strings.HasSuffix(key, "com.baiz.capture.AppCatalog"):
		return []byte(`baiz_apps=[{"package":"com.example.app","name":"示例购物"},{"package":"com.other.pkg","name":"Example Reader"}]`), nil
	case strings.HasSuffix(key, "shell pm path com.baiz.capture"):
		return []byte("package:/data/app/companion/base.apk"), nil
	case strings.Contains(key, "shell pm path"):
		return []byte("package:/data/app/test/base.apk\npackage:/data/app/test/split_config.apk\n"), nil
	case strings.Contains(key, "shell dumpsys package"):
		return []byte("Package com.example.app versionName=1.0"), nil
	case strings.Contains(key, "shell pidof"):
		return []byte("241\n"), nil
	case strings.Contains(key, "logcat"):
		if !strings.Contains(key, "--pid=241") {
			panic("unfiltered logs")
		}
		return []byte("synthetic process log"), nil
	case strings.Contains(key, "shell stat"):
		return []byte("8\n"), nil
	case strings.Contains(key, "shell pm list packages"):
		return []byte("package:com.example.app\r\npackage:com.other.pkg\r\n"), nil
	case strings.Contains(key, " pull "):
		return []byte("copied"), os.WriteFile(args[len(args)-1], []byte("PK\x03\x04test"), 0600)
	}
	return f.base.Run(ctx, binary, args...)
}
func TestResourceCaptureOwnershipFilesAndSamples(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	other := testProject(t, s)
	task := testTask(t, s, p, "reverse")
	di, e := NewDeviceIntegration(s, "fake", "fake", device.Options{Runner: &captureRunner{}, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer di.Close()
	h, e := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: di})
	if e != nil {
		t.Fatal(e)
	}
	body := `{"project_id":"` + p.ID + `","task_id":"` + task.ID + `","serial":"emulator-5554","package":"com.example.app","apks":true,"logs":true}`
	if r := call(h, "POST", "/api/resources", body); r.Code != 403 {
		t.Fatal(r.Code, r.Body)
	}
	if r := call(h, "POST", "/api/devices/emulator-5554/register", `{}`); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	r := call(h, "POST", "/api/resources", body)
	if r.Code != 202 {
		t.Fatal(r.Code, r.Body)
	}
	var job ResourceCapture
	json.Unmarshal(r.Body.Bytes(), &job)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.transaction(func(tx *sql.Tx) error { job, _ = get[ResourceCapture](tx, "resource_capture", job.ID); return nil })
		if job.Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job.Status != "completed" || len(job.Files) != 4 {
		t.Fatal(job)
	}
	state, _ := s.StateFor(p.ID, task.ID)
	if len(state.Samples) != 2 {
		t.Fatal("split APKs not ingested", state.Samples)
	}
	url := "/api/resources/" + job.ID + "/files/" + job.Files[0].ID + "?project_id="
	if r = call(h, "GET", url+other.ID, ""); r.Code != 403 {
		t.Fatal("cross project file leak", r.Code)
	}
	r = call(h, "GET", url+p.ID+"&task_id="+task.ID, "")
	if r.Code != 200 || r.Header().Get("Content-Disposition") == "" || r.Body.Len() == 0 {
		t.Fatal(r.Code, r.Body)
	}
	r = call(h, "GET", "/api/resources?project_id="+other.ID, "")
	if r.Body.String() != "[]\n" {
		t.Fatal("cross project list leak", r.Body)
	}
}
func TestProjectOnlyCaptureListsPackagesAndIngestsSample(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	di, e := NewDeviceIntegration(s, "fake", "fake", device.Options{Runner: &captureRunner{}, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer di.Close()
	h, e := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: di})
	if e != nil {
		t.Fatal(e)
	}
	if r := call(h, "GET", "/api/devices/emulator-5554/packages", ""); r.Code != 403 {
		t.Fatal("unregistered packages listing", r.Code, r.Body)
	}
	if r := call(h, "POST", "/api/devices/emulator-5554/register", `{}`); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	r := call(h, "GET", "/api/devices/emulator-5554/packages", "")
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	var listing struct {
		Serial   string               `json:"serial"`
		Packages []string             `json:"packages"`
		Apps     []device.Application `json:"apps"`
	}
	if e = json.Unmarshal(r.Body.Bytes(), &listing); e != nil || listing.Serial != "emulator-5554" || len(listing.Packages) != 2 {
		t.Fatal(e, listing)
	}
	if len(listing.Apps) != 2 || listing.Apps[0].Name != "示例购物" || listing.Apps[1].Name != "Example Reader" {
		t.Fatal("app names missing", listing)
	}
	body := `{"project_id":"` + p.ID + `","serial":"emulator-5554","package":"com.example.app","apks":true,"logs":false}`
	if r = call(h, "POST", "/api/resources", body); r.Code != 202 {
		t.Fatal(r.Code, r.Body)
	}
	var job ResourceCapture
	if e = json.Unmarshal(r.Body.Bytes(), &job); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.transaction(func(tx *sql.Tx) error { job, _ = get[ResourceCapture](tx, "resource_capture", job.ID); return nil })
		if job.Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job.Status != "completed" {
		t.Fatal(job)
	}
	sampleID := ""
	for _, file := range job.Files {
		if file.SampleID != "" {
			sampleID = file.SampleID
			break
		}
	}
	if sampleID == "" {
		t.Fatal("no sample ingested", job.Files)
	}
	var sample Sample
	if e = s.transaction(func(tx *sql.Tx) error {
		var e error
		sample, e = get[Sample](tx, "sample", sampleID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if sample.ProjectID != p.ID || sample.TaskID != "" || sample.Source != "runtime_capture" {
		t.Fatal("sample ownership wrong", sample)
	}
}

func TestInterruptedCaptureAndRuntimeAreAudited(t *testing.T) {
	s := testStore(t)
	root := s.Root
	s.transaction(func(tx *sql.Tx) error {
		save(tx, "resource_capture", "cap", ResourceCapture{ID: "cap", Status: "running"})
		return save(tx, "runtime_run", "run", RuntimeRun{ID: "run", Status: "running", ThreadID: "preserved-thread"})
	})
	s.Close()
	next, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	di, e := NewDeviceIntegration(next, "fake", "fake")
	if e != nil {
		t.Fatal(e)
	}
	defer di.Close()
	next.transaction(func(tx *sql.Tx) error {
		job, _ := get[ResourceCapture](tx, "resource_capture", "cap")
		run, _ := get[RuntimeRun](tx, "runtime_run", "run")
		if job.Status != "interrupted" || run.Status != "interrupted" || run.ThreadID != "preserved-thread" {
			t.Fatal(job, run)
		}
		return nil
	})
}
