package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"baiz/internal/device"
)

func TestReportAppNameUsesMatchingCatalogIdentityAndNeverFilenameGuess(t *testing.T) {
	s := testStore(t)
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	rt.toolchain = Toolchain{}
	for _, item := range []Sample{{ID: "sample_catalog", Name: "测试应用", Source: "wandoujia", PackageName: "com.fixture.app", SHA256: "verified"}, {ID: "sample_upload", Name: "像应用名称.apk", Source: "upload", PackageName: "com.fixture.app", SHA256: "verified"}} {
		if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "sample", item.ID, item) }); err != nil {
			t.Fatal(err)
		}
	}
	apps := []TaskSampleIdentity{{SampleID: "sample_catalog", SHA256: "verified", APKIdentity: device.APKIdentity{Package: "com.fixture.app"}}, {SampleID: "sample_upload", SHA256: "verified", APKIdentity: device.APKIdentity{Package: "com.fixture.app"}}, {SampleID: "sample_catalog", SHA256: "other", APKIdentity: device.APKIdentity{Package: "com.fixture.app"}}}
	rt.enrichReportApps(context.Background(), apps)
	if apps[0].AppName != "测试应用" || apps[1].AppName != "" || apps[2].AppName != "" {
		t.Fatal(apps)
	}
}

func TestTaskSampleInfoReadsDraftManifestWithoutStartingTask(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	var raw bytes.Buffer
	z := zip.NewWriter(&raw)
	manifest, err := z.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = manifest.Write([]byte(`<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.fixture.draft" android:versionName="2.3.4" android:versionCode="234"><application android:label="本地草稿应用"/></manifest>`)); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	sample := Sample{ID: "sample_draft_identity", Name: "错误文件名_99.apk", SHA256: fmt.Sprintf("%x", sha256.Sum256(raw.Bytes())), Size: int64(raw.Len()), Source: "upload"}
	if err = os.MkdirAll(filepath.Join(s.Root, "samples"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(s.Root, "samples", sample.ID+".blob"), raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.transaction(func(tx *sql.Tx) error { return save(tx, "sample", sample.ID, sample) }); err != nil {
		t.Fatal(err)
	}
	mutateTask(t, s, task.ID, func(task *Task) { task.SampleID = sample.ID; task.SampleIdentities = nil })
	rt := &RuntimeIntegration{store: s}
	mux := http.NewServeMux()
	rt.registerTaskSampleInfo(mux)
	w := call(mux, "GET", "/api/tasks/"+task.ID+"/sample-info", "")
	var result struct {
		Apps []TaskSampleIdentity `json:"apps"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result.Apps) != 1 {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	if result.Apps[0].AppName != "本地草稿应用" || result.Apps[0].VersionName != "2.3.4" || result.Apps[0].Package != "com.fixture.draft" {
		t.Fatal(result)
	}
	after, _ := s.Task(task.ID)
	if after.Status != "draft" || len(after.SampleIdentities) != 0 {
		t.Fatal("metadata lookup changed execution state", after.Status)
	}
	if err = os.WriteFile(filepath.Join(s.Root, "samples", sample.ID+".blob"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	w = call(mux, "GET", "/api/tasks/"+task.ID+"/sample-info", "")
	result.Apps = nil
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Apps) != 1 || result.Apps[0].Error == "" || result.Apps[0].AppName != "" {
		t.Fatal("unverified identity accepted", w.Body.String(), err)
	}
}

func TestTaskSampleInfoEnrichesNamesWithoutGuessingVersionOrChangingTask(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := &RuntimeIntegration{store: s}
	for _, sample := range []Sample{{ID: "sample_catalog", Name: "已登记应用", Source: "wandoujia", PackageName: "com.fixture.app", SHA256: "verified", VersionName: "99.99"}, {ID: "sample_upload", Name: "品牌猜测_99.apk", Source: "upload", PackageName: "com.fixture.other", SHA256: "uploaded"}} {
		if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "sample", sample.ID, sample) }); err != nil {
			t.Fatal(err)
		}
	}
	mutateTask(t, s, task.ID, func(task *Task) {
		task.SampleIdentities = []TaskSampleIdentity{{SampleID: "sample_catalog", SHA256: "verified", APKIdentity: device.APKIdentity{Package: "com.fixture.app", VersionName: "1.2.3"}}, {SampleID: "sample_upload", SHA256: "uploaded", APKIdentity: device.APKIdentity{Package: "com.fixture.other", VersionName: "4.5.6"}}}
	})
	before, _ := s.Task(task.ID)
	mux := http.NewServeMux()
	rt.registerTaskSampleInfo(mux)
	w := call(mux, "GET", "/api/tasks/"+task.ID+"/sample-info", "")
	var result struct {
		Apps []TaskSampleIdentity `json:"apps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result.Apps) != 2 {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	if result.Apps[0].AppName != "已登记应用" || result.Apps[0].VersionName != "1.2.3" || result.Apps[1].AppName != "" {
		t.Fatal(result)
	}
	after, _ := s.Task(task.ID)
	if after.Status != before.Status || after.UpdatedAt != before.UpdatedAt || after.SampleIdentities[0].AppName != "" {
		t.Fatal("display lookup rewrote task")
	}
	if w := call(mux, "GET", "/api/tasks/task_missing/sample-info", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
