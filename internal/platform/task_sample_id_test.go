package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskSampleIDPersistsForBackendDirection(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	p := testProject(t, s)
	sample := Sample{ID: "sample-backend", Name: "hooked.apk", Platform: "android", Size: 5, SHA256: strings.Repeat("b", 64), CreatedAt: now()}
	if err = s.AddSample(sample); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTaskWithOptions(p.ID, "服务端联动样本", "backend", "https://api.baiz.test/api", "服务端验证", TaskOptions{SampleID: sample.ID})
	if err != nil {
		t.Fatal(err)
	}
	if task.SampleID != sample.ID {
		t.Fatalf("sample id not persisted: %q", task.SampleID)
	}
	loaded, err := s.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SampleID != sample.ID {
		t.Fatalf("reloaded sample id mismatch: %q", loaded.SampleID)
	}
	if _, err = s.CreateTaskWithOptions(p.ID, "未知样本", "backend", "https://api.baiz.test/api", "服务端验证", TaskOptions{SampleID: "missing-sample"}); err == nil {
		t.Fatal("expected unknown sample id to be rejected")
	}
}

func sampleInputFixture(t *testing.T, s *Store, id string) Sample {
	t.Helper()
	data := []byte("synthetic APK input for workspace routing")
	digest := sha256.Sum256(data)
	sample := Sample{ID: id, Name: id + ".apk", Platform: "android", Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:]), CreatedAt: now()}
	if err := os.MkdirAll(filepath.Join(s.Root, "samples"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Root, "samples", id+".blob"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSample(sample); err != nil {
		t.Fatal(err)
	}
	return sample
}

func TestExplicitSamplesReachWorkspaceAcrossDirections(t *testing.T) {
	for _, module := range []string{"backend", "reverse", "both"} {
		t.Run(module, func(t *testing.T) {
			s := testStore(t)
			p := executionProject(t, s, testProject(t, s))
			saveProvider(t, s)
			sample := sampleInputFixture(t, s, "selected-apk")
			unrelated := sampleInputFixture(t, s, "unrelated-apk")
			options := TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test"}}
			entry := "https://api.baiz.test/api"
			switch module {
			case "backend":
				options.SampleID = sample.ID
			case "reverse":
				entry = "sample:" + sample.ID
			case "both":
				options.ClientEntry = "sample:" + sample.ID
			}
			task, err := s.CreateTaskWithOptions(p.ID, "APK 输入验证", module, entry, "只读验证", options)
			if err != nil {
				t.Fatal(err)
			}
			rt := NewRuntimeIntegration(s, "fake")
			defer rt.Close()
			for _, direction := range selectedModules(task) {
				spec, _, err := rt.prepare(task, direction, "", nil)
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(filepath.Join(spec.Workspace, sample.ID+".blob"))
				if err != nil {
					t.Fatal("selected APK missing from executor workspace", err)
				}
				digest := sha256.Sum256(data)
				if hex.EncodeToString(digest[:]) != sample.SHA256 {
					t.Fatal("APK changed during preparation")
				}
				if _, err = os.Stat(filepath.Join(spec.Workspace, unrelated.ID+".blob")); !os.IsNotExist(err) {
					t.Fatal("unselected APK was staged", err)
				}
			}
		})
	}
}

func TestMissingAndCorruptBackendSampleFailBeforeExecution(t *testing.T) {
	for _, scenario := range []string{"missing_record", "corrupt_file"} {
		t.Run(scenario, func(t *testing.T) {
			s := testStore(t)
			p := executionProject(t, s, testProject(t, s))
			saveProvider(t, s)
			sample := sampleInputFixture(t, s, "backend-apk")
			task, err := s.CreateTaskWithOptions(p.ID, "样本完整性", "backend", "https://api.baiz.test/api", "只读验证", TaskOptions{Mode: "native", SampleID: sample.ID, Runtime: ExecutionSelection{ProviderID: "test"}})
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "missing_record" {
				if err = s.transaction(func(tx *sql.Tx) error {
					_, e := tx.Exec("DELETE FROM records WHERE kind='sample' AND id=?", sample.ID)
					return e
				}); err != nil {
					t.Fatal(err)
				}
				if _, err = s.Action(task.ID, "start"); err == nil {
					t.Fatal("missing explicit sample was queued")
				}
				current, e := s.Task(task.ID)
				if e != nil || current.Status != "draft" {
					t.Fatal("rejected queue request changed task", e)
				}
			} else {
				if err = os.WriteFile(filepath.Join(s.Root, "samples", sample.ID+".blob"), []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			rt := NewRuntimeIntegration(s, "fake")
			defer rt.Close()
			if _, _, err = rt.prepare(task, "backend", "", nil); err == nil {
				t.Fatal("invalid explicit sample passed preparation", scenario)
			}
		})
	}
}
