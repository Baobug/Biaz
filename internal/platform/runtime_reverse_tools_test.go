package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reverseArchiveFixture(t *testing.T, rt *RuntimeIntegration, sample Sample) Sample {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for _, entry := range []struct{ name, text string }{{"classes.dex", string(makeDEXFixture("example.First"))}, {"classes2.dex", string(makeDEXFixture("example.Second"))}, {"lib/arm64-v8a/libfixture.so", "BAIZ2_NATIVE_FIXTURE_MARKER"}} {
		file, err := archive.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		file.Write([]byte(entry.text))
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buffer.Bytes()
	sum := sha256.Sum256(raw)
	sample.Size = int64(len(raw))
	sample.SHA256 = hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(rt.store.Root, "samples", sample.ID+".blob"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "sample", sample.ID, sample) }); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"apktool", "apkanalyzer", "dexdump", "apksigner", "strings"} {
		rt.toolchain.Tools = append(rt.toolchain.Tools, ToolStatus{ID: id, Available: true, Path: rt.toolchain.JadxCLIPath()})
	}
	return sample
}

func awaitReverseLaunches(t *testing.T, path string, count int) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		raw, _ := os.ReadFile(path)
		if strings.Count(string(raw), "\n") >= count {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected %d launches", count)
}

func TestOfflineReverseProfilesShareQueueDeduplicateAndKeepArtifacts(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	sample = reverseArchiveFixture(t, rt, sample)
	allowReverseOverlap(t, rt, launches, release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	profiles := []reverseToolRequest{{Tool: "jadx", Mode: "full"}, {Tool: "apktool"}, {Tool: "manifest"}, {Tool: "dex_index"}, {Tool: "dexdump", Member: "classes2.dex"}, {Tool: "apk_signatures"}, {Tool: "native_strings", Member: "lib/arm64-v8a/libfixture.so"}}
	jobs := []decompileJob{}
	for _, profile := range profiles {
		profile.SampleID = sample.ID
		job, err := rt.startReverseTool(ctx, task, profile)
		if err != nil {
			t.Fatal(profile, err)
		}
		again, err := rt.startReverseTool(ctx, task, profile)
		if err != nil || job.ID != again.ID || job.done != again.done {
			t.Fatal("lost profile coalescing", profile, err)
		}
		jobs = append(jobs, job)
	}
	legacy, err := rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full"})
	if err != nil || legacy.ID != jobs[0].ID {
		t.Fatal("legacy API created another JVM", err)
	}
	os.WriteFile(release, []byte("ready"), 0600)
	for _, job := range jobs {
		if result := awaitDecompile(t, rt, task, job); result.Status != "completed" {
			t.Fatal(job.Tool, result)
		}
	}
	raw, _ := os.ReadFile(launches)
	if strings.Count(string(raw), "\n") != len(profiles)-1 || strings.Contains(string(raw), " -f ") {
		t.Fatal(string(raw))
	}
	for _, snippet := range []string{"manifest print", "verify --print-certs", "-a -n 8"} {
		if !strings.Contains(string(raw), snippet) {
			t.Fatal("missing fixed profile", snippet)
		}
	}
	dex, _ := os.ReadFile(filepath.Join(task.WorkDirectory, jobs[4].Output, "input.dex"))
	if string(dex) != string(makeDEXFixture("example.Second")) {
		t.Fatal("wrong DEX extraction", string(dex))
	}
	native, _ := os.ReadFile(filepath.Join(task.WorkDirectory, jobs[6].Output, "input.so"))
	if string(native) != "BAIZ2_NATIVE_FIXTURE_MARKER" {
		t.Fatal(string(native))
	}
}

func TestToolConcurrencyChangesApplyToWaitingJobsWithoutKillingRunningJobs(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	sample = reverseArchiveFixture(t, rt, sample)
	// This fake worker allows overlap; the queue, rather than a script mutex,
	// must enforce the currently configured admission limit.
	setReverseFixtureMode(t, rt, "started")
	limits := defaultRuntimeLimits()
	limits.ToolConcurrency = 1
	limits.ToolMemoryMiB = 8192
	if _, err := rt.store.SaveRuntimeLimits(limits); err != nil {
		t.Fatal(err)
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	first, err := rt.startReverseTool(ctx1, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full"})
	if err != nil {
		t.Fatal(err)
	}
	awaitReverseLaunches(t, launches, 1)
	second, err := rt.startReverseTool(ctx2, task, reverseToolRequest{Tool: "apktool", SampleID: sample.ID})
	if err != nil {
		t.Fatal(err)
	}
	limits.ToolConcurrency = 2
	if _, err = rt.store.SaveRuntimeLimits(limits); err != nil {
		t.Fatal(err)
	}
	awaitReverseLaunches(t, launches, 2)
	limits.ToolConcurrency = 1
	if _, err = rt.store.SaveRuntimeLimits(limits); err != nil {
		t.Fatal(err)
	}
	third, err := rt.startReverseTool(ctx3, task, reverseToolRequest{Tool: "dexdump", SampleID: sample.ID, Member: "classes2.dex"})
	if err != nil {
		t.Fatal(err)
	}
	cancel1()
	awaitDecompile(t, rt, task, first)
	// One running process remains: the reduced limit must keep the third queued.
	time.Sleep(150 * time.Millisecond)
	raw, _ := os.ReadFile(launches)
	if strings.Count(string(raw), "\n") != 2 {
		t.Fatal("lowering limit admitted an extra job", string(raw))
	}
	current, err := rt.decompileStatus(task, second.ID)
	if err != nil || current.Status != "running" {
		t.Fatal("settings killed active work", current, err)
	}
	cancel2()
	awaitDecompile(t, rt, task, second)
	awaitReverseLaunches(t, launches, 3)
	os.WriteFile(release, []byte("ready"), 0600)
	if result := awaitDecompile(t, rt, task, third); result.Status != "completed" {
		t.Fatal(result)
	}
}

func TestReverseToolRequestRejectsArbitraryCommandsAndArchivePaths(t *testing.T) {
	rt, task, sample, _, _ := decompileFixture(t)
	sample = reverseArchiveFixture(t, rt, sample)
	for _, request := range []reverseToolRequest{{Tool: "/bin/sh"}, {Tool: "apktool", Class: "extra"}, {Tool: "dexdump", Member: "../classes.dex"}, {Tool: "dexdump", Member: "classes.dex;id"}, {Tool: "dexdump", Member: "classes" + strings.Repeat("1", 2000) + ".dex"}, {Tool: "native_strings", Member: "/etc/passwd"}, {Tool: "native_strings", Member: "lib/../../key.so"}, {Tool: "manifest", Member: "classes.dex"}} {
		request.SampleID = sample.ID
		if _, err := rt.startReverseTool(context.Background(), task, request); err == nil {
			t.Fatal("accepted unsafe profile", request)
		}
	}
	if _, err := extractReverseMember(filepath.Join(rt.store.Root, "samples", sample.ID+".blob"), "missing", t.TempDir()); err == nil {
		t.Fatal("missing member accepted")
	}
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	token, session := rt.issueIntelSession(task.ProjectID, task.ID, "queue", "run", newSecretSet())
	defer rt.revokeIntelSession(session)
	session.context = ctx
	for _, test := range []struct {
		body, token string
		status      int
	}{{`{"tool":"manifest","sample_id":"` + sample.ID + `"}`, "", 401}, {`{"tool":"manifest","sample_id":"other"}`, token, 400}, {`{"tool":"manifest","sample_id":"` + sample.ID + `","command":"id"}`, token, 400}} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:39190/api/internal/reverse/start", strings.NewReader(test.body))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+test.token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != test.status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	// The JSON embedding must accept the exact public tool schema.
	raw, _ := json.Marshal(reverseToolRequest{Tool: "manifest", SampleID: sample.ID})
	var decoded struct {
		reverseToolRequest
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Tool != "manifest" {
		t.Fatal(decoded, err)
	}
}
