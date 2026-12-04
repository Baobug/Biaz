package platform

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"baiz/internal/device"
	"baiz/internal/research"
)

func makeDEXFixture(names ...string) []byte {
	n := len(names)
	data := make([]byte, 112+n*40)
	copy(data, []byte("dex\n035\x00"))
	binary.LittleEndian.PutUint32(data[36:], 112)
	binary.LittleEndian.PutUint32(data[40:], 0x12345678)
	for _, v := range []struct{ off, count, start int }{{56, n, 112}, {64, n, 112 + n*4}, {96, n, 112 + n*8}} {
		binary.LittleEndian.PutUint32(data[v.off:], uint32(v.count))
		binary.LittleEndian.PutUint32(data[v.off+4:], uint32(v.start))
	}
	for i, name := range names {
		descriptor := "L" + strings.ReplaceAll(name, ".", "/") + ";"
		binary.LittleEndian.PutUint32(data[112+i*4:], uint32(len(data)))
		binary.LittleEndian.PutUint32(data[112+n*4+i*4:], uint32(i))
		binary.LittleEndian.PutUint32(data[112+n*8+i*32:], uint32(i))
		data = append(data, byte(len(descriptor)))
		data = append(data, []byte(descriptor)...)
		data = append(data, 0)
	}
	binary.LittleEndian.PutUint32(data[32:], uint32(len(data)))
	return data
}
func allowReverseOverlap(t *testing.T, rt *RuntimeIntegration, launches, release string) {
	t.Helper()
	setReverseFixtureMode(t, rt, "overlap")
}

func TestDEXClassIndexRejectsBadOffsetsAndCancels(t *testing.T) {
	valid := makeDEXFixture("example.A", "example.B$Inner")
	got := []string{}
	if err := indexDEXClasses(context.Background(), bytes.NewReader(valid), int64(len(valid)), func(s string) error { got = append(got, s); return nil }); err != nil || strings.Join(got, ",") != "example.A,example.B$Inner" {
		t.Fatal(got, err)
	}
	for _, off := range []int{32, 40, 60, 68, 100, 112} {
		bad := bytes.Clone(valid)
		binary.LittleEndian.PutUint32(bad[off:], 0xffffffff)
		if err := indexDEXClasses(context.Background(), bytes.NewReader(bad), int64(len(bad)), func(string) error { return nil }); err == nil {
			t.Fatalf("accepted corrupt offset %d", off)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := indexDEXClasses(ctx, bytes.NewReader(valid), int64(len(valid)), func(string) error { return nil }); err == nil {
		t.Fatal("cancel ignored")
	}
}

func TestDefaultDecompileBuildsLightIndexWhileHeavyWorkRuns(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	sample = reverseArchiveFixture(t, rt, sample)
	heavy, err := rt.startReverseTool(context.Background(), task, reverseToolRequest{Tool: "jadx", Mode: "full", SampleID: sample.ID})
	if err != nil {
		t.Fatal(err)
	}
	awaitLaunch(t, launches)
	light, err := rt.startDecompile(context.Background(), task, sample.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	result := awaitDecompile(t, rt, task, light)
	if result.Status != "completed" || result.Lane != "light" || result.Tool != "dex_index" {
		t.Fatal(result)
	}
	raw, _ := os.ReadFile(filepath.Join(task.WorkDirectory, result.Output, "classes.tsv"))
	if !strings.Contains(string(raw), "example.Second\tclasses2.dex") || len(raw) > 1024 {
		t.Fatal(string(raw))
	}
	current, _ := rt.decompileStatus(task, heavy.ID)
	if current.Status != "running" {
		t.Fatal("index waited for heavy tool", current.Status)
	}
	os.WriteFile(release, []byte("ready"), 0600)
	awaitDecompile(t, rt, task, heavy)
}

func TestSampleCacheCopiesAcrossTasksAndRejectsCorruption(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	sample = reverseArchiveFixture(t, rt, sample)
	os.WriteFile(release, []byte("ready"), 0600)
	first, err := rt.startDecompile(context.Background(), task, sample.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	first = awaitDecompile(t, rt, task, first)
	newTask := func() Task {
		v, e := rt.store.CreateTask(task.ProjectID, "cache consumer", "reverse", "sample:"+sample.ID, "fixture")
		if e != nil {
			t.Fatal(e)
		}
		v.Status = "running"
		return v
	}
	secondTask := newTask()
	second, err := rt.startDecompile(context.Background(), secondTask, sample.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	second = awaitDecompile(t, rt, secondTask, second)
	if second.Status != "completed" || !second.CacheHit || second.CacheScope != "sample" {
		t.Fatal(second)
	}
	root2, _ := rt.store.taskDirectory(secondTask)
	root1, _ := rt.store.taskDirectory(task)
	os.WriteFile(filepath.Join(root2, second.Output, "classes.tsv"), []byte("agent edited"), 0600)
	raw, _ := os.ReadFile(filepath.Join(root1, first.Output, "classes.tsv"))
	if strings.Contains(string(raw), "agent edited") {
		t.Fatal("cache uses mutable hardlinks")
	}
	cache, _ := rt.reverseCacheRoot()
	os.WriteFile(filepath.Join(cache, first.ID, "output", "classes.tsv"), []byte("corrupt cache"), 0600)
	thirdTask := newTask()
	third, err := rt.startDecompile(context.Background(), thirdTask, sample.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	third = awaitDecompile(t, rt, thirdTask, third)
	if third.CacheHit || third.Status != "completed" {
		t.Fatal("corrupt cache reused", third)
	}
	if raw, _ := os.ReadFile(launches); len(raw) > 0 {
		t.Fatal("native index started a JVM")
	}
}

func TestOOMIsExplicitAndPartialFilesSurvive(t *testing.T) {
	rt, task, sample, _, _ := decompileFixture(t)
	setReverseFixtureMode(t, rt, "oom")
	job, err := rt.startDecompile(context.Background(), task, sample.ID, "example.A")
	if err != nil {
		t.Fatal(err)
	}
	job = awaitDecompile(t, rt, task, job)
	if job.Status != "partial" || job.ErrorKind != "oom" || !strings.Contains(job.Error, "定向") || job.StartedAt == "" || job.EndedAt == "" {
		t.Fatal(job)
	}
	if _, err = os.Stat(filepath.Join(task.WorkDirectory, job.Log)); err != nil {
		t.Fatal(err)
	}
}

func TestResearchDeduplicatesOnlyIdenticalBoundFacts(t *testing.T) {
	s := testStore(t)
	task := testTask(t, s, testProject(t, s), "reverse")
	for _, value := range []string{"same probe", "same probe", "different route"} {
		_, err := s.CreateIntelRecord(IntelInput{ProjectID: task.ProjectID, TaskID: task.ID, Type: "note", Name: "same title", Value: value, Source: "fixture", Research: &research.Record{Kind: "weak_signal", Truth: research.Unknown}})
		if err != nil {
			t.Fatal(err)
		}
	}
	err := s.transaction(func(tx *sql.Tx) error {
		plan, err := validationResearchPlan(tx, task)
		if err != nil {
			return err
		}
		if len(plan) != 2 || len(plan[0].SourceIDs) != 2 {
			t.Fatal(plan)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPlatformReportFactsUseManifestAndHostCounts(t *testing.T) {
	task := Task{SampleIdentities: []TaskSampleIdentity{{SampleID: "sample", SHA256: "sha", APKIdentity: device.APKIdentity{Package: "com.example", VersionName: "8.3.1", VersionCode: "8031300"}}}, Validation: &ValidationStage{Candidates: []ValidationCandidate{{Status: "reproduced"}, {Status: "blocked"}, {Status: "not_reproduced"}}}}
	raw := taskReportFacts(task)
	if !strings.Contains(raw, "8.3.1") || !strings.Contains(raw, "局部现象复现 1、未复现 1、受阻 1") {
		t.Fatal(raw)
	}
	issues := reportFactIssues("- 样本：com.example 8.85.0。\n2 项复现了页面，8 项 JSBridge 调用链未复现，5 项因缺前提 blocked。", task)
	if len(issues) != 4 {
		t.Fatal("version/count conflicts were not flagged", issues)
	}
}

func TestSingleClassCanReuseAnotherTasksBatchCache(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	os.WriteFile(release, []byte("ready"), 0600)
	first, err := rt.startDecompile(context.Background(), task, sample.ID, "example.A")
	if err != nil {
		t.Fatal(err)
	}
	first = awaitDecompile(t, rt, task, first)
	staging := t.TempDir()
	os.MkdirAll(filepath.Join(staging, "output", "sources", "example"), 0700)
	for _, class := range []string{"A", "B"} {
		os.WriteFile(filepath.Join(staging, "output", "sources", "example", class+".java"), []byte("class "+class+" {}"), 0600)
	}
	os.WriteFile(filepath.Join(staging, "tool.log"), []byte("BAIZ2_PROGRESS 2 2\n"), 0600)
	batch := first
	batch.ID = strings.Repeat("b", 64)
	batch.Class = ""
	batch.Classes = []string{"example.A", "example.B"}
	rt.publishReverseCache(context.Background(), staging, sample, batch)
	consumer, err := rt.store.CreateTask(task.ProjectID, "batch cache consumer", "reverse", "sample:"+sample.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	consumer.Status = "running"
	job, err := rt.startDecompile(context.Background(), consumer, sample.ID, "example.B")
	if err != nil {
		t.Fatal(err)
	}
	job = awaitDecompile(t, rt, consumer, job)
	if !job.CacheHit || job.CacheScope != "sample" || job.SourceFile == "" || job.Status != "completed" {
		t.Fatal(job)
	}
	raw, _ := os.ReadFile(launches)
	if strings.Count(string(raw), "\n") != 1 {
		t.Fatal("batch cache launched another JVM")
	}
}

func TestReverseProducerOrderCannotDeadlockAcrossTasks(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	other, err := rt.store.CreateTask(task.ProjectID, "second consumer", "reverse", "sample:"+sample.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	root1, _ := rt.store.taskDirectory(task)
	root2, _ := rt.store.taskDirectory(other)
	source, _ := rt.store.sampleFile(sample)
	id := strings.Repeat("a", 64)
	makeJob := func() *decompileJob {
		return &decompileJob{ID: id, SampleID: sample.ID, Tool: "jadx", Class: "example.A", Profile: "fixture", Lane: "heavy", MemoryMiB: 4096, Status: "queued", CreatedAt: now(), UpdatedAt: now(), Output: filepath.Join("artifacts", "decompile", id, "output"), Log: filepath.Join("artifacts", "decompile", id, "jadx.log"), done: make(chan struct{})}
	}
	a, b := makeJob(), makeJob()
	writeDecompileManifest(root1, a)
	writeDecompileManifest(root2, b)
	rt.decompiler.mu.Lock()
	rt.decompiler.jobs = map[string]*decompileJob{root1 + ":" + id: a, root2 + ":" + id: b}
	rt.decompiler.waiters = []*decompileJob{a, b}
	rt.decompiler.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Deliberately run the second goroutine first, reversing FIFO order.
	go rt.runDecompile(ctx, root2, source, sample, rt.toolchain, rt.toolchain.JadxCLIPath(), b)
	time.Sleep(30 * time.Millisecond)
	go rt.runDecompile(ctx, root1, source, sample, rt.toolchain, rt.toolchain.JadxCLIPath(), a)
	awaitLaunch(t, launches)
	os.WriteFile(release, []byte("ready"), 0600)
	awaitDecompile(t, rt, task, decompileJob{ID: id, done: a.done})
	result := awaitDecompile(t, rt, other, decompileJob{ID: id, done: b.done})
	if !result.CacheHit || result.Status != "completed" {
		t.Fatal("second consumer did not reuse producer", result)
	}
	raw, _ := os.ReadFile(launches)
	if strings.Count(string(raw), "\n") != 1 {
		t.Fatal("duplicate producer", string(raw))
	}
}

// Opt-in offline verification against an installed JADX and an existing APK.
// No model/device/network calls; all generated files belong to t.TempDir().
func TestInstalledJadxBatchAndClassIndexOffline(t *testing.T) {
	source := os.Getenv("BAIZ2_TEST_JADX_APK")
	if source == "" {
		t.Skip("set BAIZ2_TEST_JADX_APK for offline measurement")
	}
	rt := NewRuntimeIntegration(testStore(t), "fake")
	defer rt.Close()
	tc := DetectToolchain()
	out := t.TempDir()
	log := new(bytes.Buffer)
	at := time.Now()
	if err := writeDEXClassIndex(context.Background(), source, out, log); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(filepath.Join(out, "classes.tsv"))
	t.Logf("native class index: %s, %d bytes, %s", time.Since(at), info.Size(), log.String())
	identity, err := device.ReadAPKIdentity(source)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(identity)
	t.Logf("manifest identity: %s", raw)
	batchOut := t.TempDir()
	classes := []string{"com.bilibili.lib.blrouter.BLRouter", "com.bilibili.lib.blrouter.RouteRequest"}
	binary, args, err := rt.batchCommand(tc, tc.JadxCLIPath(), source, batchOut, classes)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	at = time.Now()
	result, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("batch: %v %s", err, result)
	}
	t.Logf("two classes one JVM: %s, %s", time.Since(at), result)
	for _, class := range classes {
		if info, err := os.Stat(filepath.Join(batchOut, "sources", strings.ReplaceAll(class, ".", "/")+".java")); err != nil || info.Size() == 0 {
			t.Fatal("requested source absent", class, err)
		}
	}
}
