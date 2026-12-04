package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"baiz/internal/appstore"
)

type mockAppStoreSource struct {
	download func(context.Context, string, string) (appstore.StoreDownloadResult, error)
	icon     func(context.Context, string) ([]byte, string, error)
}

func (m *mockAppStoreSource) Search(context.Context, string) ([]appstore.StoreSearchResult, error) {
	return []appstore.StoreSearchResult{}, nil
}
func (m *mockAppStoreSource) Lookup(context.Context, string) (appstore.StoreApp, error) {
	return appstore.StoreApp{Package: "com.synthetic.app", Name: "synthetic", VersionCode: "1"}, nil
}
func (m *mockAppStoreSource) FetchIcon(ctx context.Context, ref string) ([]byte, string, error) {
	if m.icon != nil {
		return m.icon(ctx, ref)
	}
	return nil, "", errors.New("no icon")
}
func (m *mockAppStoreSource) Download(ctx context.Context, ref, dir string) (appstore.StoreDownloadResult, error) {
	if m.download != nil {
		return m.download(ctx, ref, dir)
	}
	return appstore.StoreDownloadResult{}, errors.New("unexpected download")
}

func syntheticStoreAPK(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, e := z.Create("AndroidManifest.xml")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("synthetic-manifest")); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func waitAppStoreJob(t *testing.T, a *AppStoreIntegration, jobID, status string) AppStoreDownloadJob {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		job, e := a.Job(jobID)
		if e != nil {
			t.Fatal(e)
		}
		if job.Status == status {
			return job
		}
		if job.Status == "failed" && status != "failed" {
			t.Fatalf("job failed unexpectedly: %s", job.Error)
		}
		time.Sleep(5 * time.Millisecond)
	}
	job, _ := a.Job(jobID)
	t.Fatalf("job did not become %s: %+v", status, job)
	return job
}
func appStoreHandler(t *testing.T, s *Store, a *AppStoreIntegration) http.Handler {
	t.Helper()
	h, e := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{AppStore: a})
	if e != nil {
		t.Fatal(e)
	}
	return h
}
func TestAppStoreAPIImportsValidatedSyntheticAPK(t *testing.T) {
	data := syntheticStoreAPK(t)
	md := md5.Sum(data)
	sha := sha256.Sum256(data)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer cdn.Close()
	storeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps/com.synthetic.app":
			http.Redirect(w, r, "/apps/123", 301)
		case "/apps/123/download":
			w.Header().Set("Location", cdn.URL+"/app.apk?pkg=com.synthetic.app&vcode=12&vname=1.2&fname=synthetic&md5="+hex.EncodeToString(md[:]))
			w.WriteHeader(302)
		case "/search":
			fmt.Fprint(w, `<li class="search-item"><a class="detail-check-btn" data-app-id="123" data-app-pname="com.synthetic.app" data-app-name="synthetic"></a></li>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer storeServer.Close()
	source := appstore.NewWandoujia()
	source.Base = storeServer.URL
	source.StoreAllowHost = func(h string) bool { return h == "127.0.0.1" }
	source.AllowHost = func(h string) bool { return h == "127.0.0.1" }
	s := testStore(t)
	a, e := NewAppStoreIntegration(s, source)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	h := appStoreHandler(t, s, a)
	if response := call(h, "GET", "/api/appstore/wandoujia/search?q=synthetic", ""); response.Code != 200 || !strings.Contains(response.Body.String(), "com.synthetic.app") {
		t.Fatal(response.Code, response.Body)
	}
	if response := call(h, "GET", "/api/appstore/wandoujia/lookup?ref=com.synthetic.app", ""); response.Code != 200 || strings.Contains(response.Body.String(), cdn.URL) {
		t.Fatal("lookup leaked download address or failed", response.Code, response.Body)
	}
	project := testProject(t, s)
	response := call(h, "POST", "/api/appstore/wandoujia/download", `{"ref":"com.synthetic.app","project_id":"`+project.ID+`"}`)
	if response.Code != 202 {
		t.Fatal(response.Code, response.Body)
	}
	var envelope struct {
		Job AppStoreDownloadJob `json:"job"`
	}
	if e = json.Unmarshal(response.Body.Bytes(), &envelope); e != nil {
		t.Fatal(e)
	}
	job := waitAppStoreJob(t, a, envelope.Job.ID, "completed")
	if job.SampleID == "" || job.Sample == nil {
		t.Fatal("completed without sample")
	}
	if job.Sample.Source != "wandoujia" || job.Sample.PackageName != "com.synthetic.app" || job.Sample.VersionName != "1.2" || job.Sample.SHA256 != hex.EncodeToString(sha[:]) {
		t.Fatal("sample metadata lost", job.Sample)
	}
	saved, e := s.State()
	if e != nil || len(saved.Samples) != 1 || saved.Samples[0].ID != job.SampleID {
		t.Fatal("sample not in common library", e)
	}
	content, e := os.ReadFile(filepath.Join(s.Root, "samples", job.SampleID+".blob"))
	if e != nil || !bytes.Equal(content, data) {
		t.Fatal("blob differs", e)
	}
	for _, path := range []string{"/api/appstore/downloads", "/api/appstore/downloads/" + job.ID} {
		if response := call(h, "GET", path, ""); response.Code != 200 || !strings.Contains(response.Body.String(), job.SampleID) {
			t.Fatal(response.Code, response.Body)
		}
	}

	if _, e = s.CreateTask(project.ID, "商店样本逆向", "reverse", "sample:"+job.SampleID, "验证样本闭环"); e != nil {
		t.Fatal(e)
	}
	if response := call(h, "POST", "/api/appstore/downloads/"+job.ID+"/cancel", `{}`); response.Code != 409 {
		t.Fatal("completed cancellation permitted", response.Code)
	}
	for _, body := range []string{`{"ref":"https://evil.test/apps/123"}`, `{"ref":"123","dest_dir":"/tmp"}`} {
		if response := call(h, "POST", "/api/appstore/wandoujia/download", body); response.Code != 400 {
			t.Fatal("unsafe request accepted", response.Code, response.Body)
		}
	}
}

func TestAppStoreAsyncBoundedCancellationAndShutdown(t *testing.T) {
	var active, maximum, calls atomic.Int32
	source := &mockAppStoreSource{download: func(ctx context.Context, ref, dir string) (appstore.StoreDownloadResult, error) {
		calls.Add(1)
		current := active.Add(1)
		defer active.Add(-1)
		for {
			previous := maximum.Load()
			if current <= previous || maximum.CompareAndSwap(previous, current) {
				break
			}
		}
		os.WriteFile(filepath.Join(dir, "partial.apk.part"), []byte("partial"), 0600)
		<-ctx.Done()
		return appstore.StoreDownloadResult{}, ctx.Err()
	}}
	s := testStore(t)
	a, e := NewAppStoreIntegration(s, source)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	if calls.Load() != 0 {
		t.Fatal("constructor contacted source")
	}
	h := appStoreHandler(t, s, a)
	project := testProject(t, s)
	var jobs []AppStoreDownloadJob
	started := time.Now()
	for i := 0; i < 5; i++ {
		response := call(h, "POST", "/api/appstore/wandoujia/download", fmt.Sprintf(`{"ref":"com.synthetic.app%d","project_id":"%s"}`, i, project.ID))
		if response.Code != 202 {
			t.Fatal(response.Code, response.Body)
		}
		var envelope struct {
			Job AppStoreDownloadJob `json:"job"`
		}
		json.Unmarshal(response.Body.Bytes(), &envelope)
		jobs = append(jobs, envelope.Job)
	}
	if time.Since(started) > 500*time.Millisecond {
		t.Fatal("download POST blocked on network")
	}
	for i := 0; i < 2; i++ {
		waitAppStoreJob(t, a, jobs[i].ID, "downloading")
	}
	deadline := time.Now().Add(time.Second)
	for active.Load() != 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if active.Load() != 2 || maximum.Load() != 2 {
		t.Fatal("expected 2 bounded workers", active.Load(), maximum.Load())
	}
	if current, e := a.Job(jobs[4].ID); e != nil || current.Status != "queued" || current.BytesReceived != 0 || current.TotalBytes != 0 {
		t.Fatal("queued progress was invented", current, e)
	}
	if response := call(h, "POST", "/api/appstore/downloads/"+jobs[4].ID+"/cancel", `{}`); response.Code != 200 {
		t.Fatal(response.Code, response.Body)
	}
	if _, e = a.Cancel(jobs[0].ID); e != nil {
		t.Fatal(e)
	}
	waitAppStoreJob(t, a, jobs[0].ID, "cancelled")
	waitAppStoreJob(t, a, jobs[2].ID, "downloading")
	closed := make(chan error, 1)
	go func() { closed <- a.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not cancel workers")
	}
	if active.Load() != 0 || maximum.Load() > 2 {
		t.Fatal("worker leak", active.Load(), maximum.Load())
	}
	for _, index := range []int{1, 2, 3} {
		job, e := a.Job(jobs[index].ID)
		if e != nil || job.Status != "failed" {
			t.Fatal("unfinished job not failed on shutdown", job, e)
		}
	}
	for _, index := range []int{0, 1, 2} {
		dir, err := a.stageDirectory(jobs[index])
		if err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(filepath.Join(dir, "partial.apk.part"))
		if err != nil || string(body) != "partial" {
			t.Fatal("shutdown discarded resumable bytes", err)
		}
	}
	state, e := s.State()
	if e != nil || len(state.Samples) != 0 {
		t.Fatal("cancelled download produced sample", e)
	}
	if _, e = a.Enqueue("123"); e == nil {
		t.Fatal("closed integration accepted job")
	}
}

func TestAppStoreRestartFailsUnfinishedJobsAndCleansOwnStaging(t *testing.T) {
	s := testStore(t)
	stage := filepath.Join(s.Root, "appstore-downloads")
	if e := os.MkdirAll(filepath.Join(stage, "partial"), 0700); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(stage, "partial", "old.part"), []byte("partial"), 0600)
	// Simulate a process crash after publishing a blob but before the DB commit.
	orphanID := "sample_" + strings.Repeat("a", 24)
	if e := os.MkdirAll(filepath.Join(s.Root, "samples"), 0700); e != nil {
		t.Fatal(e)
	}
	orphanPath := filepath.Join(s.Root, "samples", orphanID+".blob")
	if e := os.WriteFile(orphanPath, []byte("uncommitted"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(stage, "partial", "sample-publication"), []byte(orphanID), 0600); e != nil {
		t.Fatal(e)
	}
	if e := s.transaction(func(tx *sql.Tx) error {
		for _, status := range []string{"queued", "downloading", "completed", "cancelled"} {
			job := AppStoreDownloadJob{ID: "old-" + status, Ref: "123", Status: status, CreatedAt: now(), UpdatedAt: now()}
			if e := save(tx, appStoreJobKind, job.ID, job); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	var downloads atomic.Int32
	source := &mockAppStoreSource{download: func(context.Context, string, string) (appstore.StoreDownloadResult, error) {
		downloads.Add(1)
		return appstore.StoreDownloadResult{}, errors.New("must not retry")
	}}
	a, e := NewAppStoreIntegration(s, source)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	for _, status := range []string{"queued", "downloading"} {
		job, e := a.Job("old-" + status)
		if e != nil || job.Status != "failed" || !strings.Contains(job.Error, "服务重启") {
			t.Fatal("restart pretended resume", job, e)
		}
	}
	for _, status := range []string{"completed", "cancelled"} {
		job, e := a.Job("old-" + status)
		if e != nil || job.Status != status {
			t.Fatal("terminal history changed", job, e)
		}
	}
	entries, e := os.ReadDir(stage)
	if e != nil || len(entries) != 0 || downloads.Load() != 0 {
		t.Fatal("restart left staging or contacted source", entries, e, downloads.Load())
	}
	if _, e := os.Stat(orphanPath); !os.IsNotExist(e) {
		t.Fatal("uncommitted blob survived crash recovery", e)
	}
}

func TestAppStoreFailureDigestAndIconDoNotPublishUnsafeData(t *testing.T) {
	data := syntheticStoreAPK(t)
	for _, test := range []struct {
		name  string
		bytes []byte
		sha   string
		fail  bool
	}{{"digest", data, strings.Repeat("0", 64), false}, {"structure", []byte("not-an-apk"), "", false}, {"network", []byte("partial"), "", true}} {
		t.Run(test.name, func(t *testing.T) {
			s := testStore(t)
			source := &mockAppStoreSource{download: func(ctx context.Context, ref, dir string) (appstore.StoreDownloadResult, error) {
				path := filepath.Join(dir, "sample.apk")
				os.WriteFile(path, test.bytes, 0600)
				if test.fail {
					return appstore.StoreDownloadResult{}, errors.New("synthetic network failure")
				}
				return appstore.StoreDownloadResult{Path: path, Package: "com.synthetic.app", Name: "synthetic", VersionCode: "1", SHA256: test.sha}, nil
			}}
			a, e := NewAppStoreIntegration(s, source)
			if e != nil {
				t.Fatal(e)
			}
			defer a.Close()
			job, e := a.Enqueue("123")
			if e != nil {
				t.Fatal(e)
			}
			waitAppStoreJob(t, a, job.ID, "failed")
			state, e := s.State()
			if e != nil || len(state.Samples) != 0 {
				t.Fatal("invalid result entered sample library", e)
			}
		})
	}
	s := testStore(t)
	source := &mockAppStoreSource{icon: func(context.Context, string) ([]byte, string, error) {
		return []byte("<script>alert(1)</script>"), "image/png", nil
	}}
	a, e := NewAppStoreIntegration(s, source)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	h := appStoreHandler(t, s, a)
	for _, raw := range []string{"https://android-artworks.25pp.com/x.png", "https://evil.test/x.svg"} {
		response := call(h, "GET", "/api/appstore/wandoujia/icon?url="+url.QueryEscape(raw), "")
		if response.Code == 200 {
			t.Fatal("unsafe icon served as same-origin image")
		}
	}
}
