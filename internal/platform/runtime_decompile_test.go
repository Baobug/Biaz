package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"baiz/internal/host"
)

// Run the test binary itself as the fake external tool, so process ownership,
// cancellation and argument handling are exercised on Windows as well as Unix.
func TestReverseFixtureHelper(t *testing.T) {
	marker := -1
	for i, arg := range os.Args {
		if arg == "baiz-reverse-fixture" {
			marker = i
			break
		}
	}
	if marker < 0 {
		return
	}
	if marker+1 >= len(os.Args) {
		os.Exit(2)
	}
	dir := os.Args[marker+1]
	modeBytes, err := os.ReadFile(filepath.Join(dir, "mode"))
	if err != nil {
		os.Exit(2)
	}
	mode := string(modeBytes)
	if mode == "oom" {
		fmt.Println("java.lang.OutOfMemoryError: Java heap space")
		os.Exit(1)
	}
	if mode == "exclusive" {
		lock, err := os.OpenFile(filepath.Join(dir, "active.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil || host.TryLock(lock) != nil {
			fmt.Println("OVERLAP")
			os.Exit(97)
		}
		defer lock.Close()
	}
	log, err := os.OpenFile(filepath.Join(dir, "launches"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	if mode == "started" {
		_, err = fmt.Fprintln(log, "started")
	} else {
		_, err = fmt.Fprintf(log, "%s|%s|%s\n", os.Getenv("JAVA_OPTS"), os.Getenv("JADX_OPTS"), strings.Join(os.Args[marker+2:], " "))
	}
	_ = log.Close()
	if err != nil {
		os.Exit(2)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func setReverseFixtureMode(t *testing.T, rt *RuntimeIntegration, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(filepath.Dir(rt.toolchain.JadxCLIPath()), "mode"), []byte(mode), 0600); err != nil {
		t.Fatal(err)
	}
}

func decompileFixture(t *testing.T) (*RuntimeIntegration, Task, Sample, string, string) {
	t.Helper()
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	sample := managedSample(t, s)
	task, err := s.CreateTask(p.ID, "decompile", "reverse", "sample:"+sample.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	task, err = s.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	launches := filepath.Join(dir, "launches")
	release := filepath.Join(dir, "release")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "jadx")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	script := "#!/bin/sh\nexec " + quote(executable) + " -test.run=TestReverseFixtureHelper -- baiz-reverse-fixture " + quote(dir) + " \"$@\"\n"
	if runtime.GOOS == "windows" {
		binary += ".bat"
		script = "@echo off\r\n\"" + executable + "\" -test.run=TestReverseFixtureHelper -- baiz-reverse-fixture \"" + dir + "\" %*\r\n"
	}
	if err = os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	rt.toolchain = Toolchain{JavaHome: dir, Tools: []ToolStatus{{ID: "jadx", Path: binary, Available: true}}}
	setReverseFixtureMode(t, rt, "exclusive")
	t.Cleanup(func() { rt.Close() })
	return rt, task, sample, launches, release
}

func awaitDecompile(t *testing.T, rt *RuntimeIntegration, task Task, job decompileJob) decompileJob {
	t.Helper()
	select {
	case <-job.done:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not stop")
	}
	value, err := rt.decompileStatus(task, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
func awaitLaunch(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, _ := os.ReadFile(path); len(raw) > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("fake tool did not start")
}

func TestDecompileConcurrentRequestsReuseOneBoundedJobAndPersistentResult(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	jobs := make([]decompileJob, 12)
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			jobs[i], errs[i] = rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full"})
		}(i)
	}
	wg.Wait()
	for i, job := range jobs {
		if errs[i] != nil || job.ID != jobs[0].ID || job.done != jobs[0].done {
			t.Fatal("duplicate job", i, errs[i])
		}
	}
	awaitLaunch(t, launches)
	if err := os.WriteFile(release, []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	result := awaitDecompile(t, rt, task, jobs[0])
	if result.Status != "completed" {
		t.Fatal(result)
	}
	raw, _ := os.ReadFile(launches)
	if strings.Count(string(raw), "\n") != 1 || !strings.Contains(string(raw), "-Xmx4096m") || !strings.Contains(string(raw), "--no-res -j 4") {
		t.Fatal(string(raw))
	}
	restarted := NewRuntimeIntegration(rt.store, "fake")
	restarted.toolchain = rt.toolchain
	defer restarted.Close()
	cached, err := restarted.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full"})
	if err != nil || cached.Status != "completed" || cached.ID != result.ID || cached.done != nil {
		t.Fatal("lost persistent result", cached, err)
	}
}

func TestClassRequestReusesFullPassWithoutAnotherJVMAndRetryCanRepair(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	ctx := context.Background()
	full, err := rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full"})
	if err != nil {
		t.Fatal(err)
	}
	awaitLaunch(t, launches)
	if err := os.WriteFile(release, []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	full = awaitDecompile(t, rt, task, full)
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(full.Output, "sources", "example", "Entry.java")
	if err := workspaceWrite(root, source, []byte("package example; class Entry {}")); err != nil {
		t.Fatal(err)
	}
	for _, restart := range []bool{false, true} {
		current := rt
		if restart {
			current = NewRuntimeIntegration(rt.store, "fake")
			current.toolchain = rt.toolchain
			defer current.Close()
		}
		cached, err := current.startDecompile(ctx, task, sample.ID, "example.Entry")
		if err != nil || !cached.CacheHit || cached.ID != full.ID || cached.SourceFile != source || cached.RequestedClass != "example.Entry" {
			t.Fatal("full pass not reused", cached, err)
		}
	}
	raw, _ := os.ReadFile(launches)
	if strings.Count(string(raw), "\n") != 1 {
		t.Fatal("cache hit started a second JVM", string(raw))
	}
	repair, err := rt.startDecompile(ctx, task, sample.ID, "example.Entry", true)
	if err != nil || repair.ID == full.ID || repair.CacheHit {
		t.Fatal("explicit repair could not bypass full-pass reuse", repair, err)
	}
	awaitDecompile(t, rt, task, repair)
}

func TestDecompileGlobalSlotQueuedCancellationAndTaskIsolation(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, err := rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full"})
	if err != nil {
		t.Fatal(err)
	}
	awaitLaunch(t, launches)
	queuedCtx, cancelQueued := context.WithCancel(ctx)
	queued, err := rt.startDecompile(queuedCtx, task, sample.ID, "test.Missing")
	if err != nil {
		t.Fatal(err)
	}
	cancelQueued()
	value := awaitDecompile(t, rt, task, queued)
	if value.Status != "cancelled" {
		t.Fatal(value)
	}
	if _, err = rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: "another-task-sample", Mode: "full"}); err == nil {
		t.Fatal("accepted unrelated sample")
	}
	if _, err = rt.startDecompile(ctx, task, sample.ID, "../outside"); err == nil {
		t.Fatal("accepted injected class")
	}
	if _, err = rt.decompileStatus(Task{ID: "other", ProjectID: task.ProjectID, StorageRoot: task.StorageRoot, WorkDirectory: task.WorkDirectory + "-other"}, first.ID); err == nil {
		t.Fatal("read another task job")
	}
	raw, _ := os.ReadFile(launches)
	if strings.Count(string(raw), "\n") != 1 {
		t.Fatal("queued job ran concurrently", string(raw))
	}
	os.WriteFile(release, []byte("ready"), 0600)
	if result := awaitDecompile(t, rt, task, first); result.Status != "completed" {
		t.Fatal(result)
	}
}

func TestDecompileDistinctJobsSerializeAndCancelledClassCanRetry(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, err := rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full"})
	if err != nil {
		t.Fatal(err)
	}
	awaitLaunch(t, launches)
	second, err := rt.startDecompile(ctx, task, sample.ID, "test.Second")
	if err != nil {
		t.Fatal(err)
	}
	// Keep the first synthetic process alive while the second worker attempts
	// to acquire the queue slot. Its mkdir mutex fails if JVMs overlap.
	time.Sleep(30 * time.Millisecond)
	os.WriteFile(release, []byte("ready"), 0600)
	for _, job := range []decompileJob{first, second} {
		if result := awaitDecompile(t, rt, task, job); result.Status != "completed" {
			t.Fatal(result)
		}
	}
	raw, _ := os.ReadFile(launches)
	if strings.Count(string(raw), "\n") != 2 {
		t.Fatal(string(raw))
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, err = rt.startDecompile(stopped, task, sample.ID, "test.Retry"); err == nil {
		t.Fatal("cancelled context admitted")
	}
	if _, err = rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full", Retry: true}); err == nil {
		t.Fatal("full retry admitted")
	}
	// Persist a cancelled targeted job, then retry in a separate directory.
	os.Remove(release)
	thirdCtx, thirdCancel := context.WithCancel(ctx)
	third, err := rt.startDecompile(thirdCtx, task, sample.ID, "test.Retry")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		raw, _ := os.ReadFile(launches)
		if strings.Count(string(raw), "\n") == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("targeted job did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	thirdCancel()
	awaitDecompile(t, rt, task, third)
	os.Remove(filepath.Join(filepath.Dir(launches), "active"))
	os.WriteFile(release, []byte("ready"), 0600)
	fourth, err := rt.startDecompile(ctx, task, sample.ID, "test.Retry", true)
	if err != nil {
		t.Fatal(err)
	}
	if fourth.Output == third.Output {
		t.Fatal("retry overwrites earlier evidence")
	}
	if result := awaitDecompile(t, rt, task, fourth); result.Status != "completed" {
		t.Fatal(result)
	}
	restarted := NewRuntimeIntegration(rt.store, "fake")
	restarted.toolchain = rt.toolchain
	defer restarted.Close()
	cached, err := restarted.startDecompile(ctx, task, sample.ID, "test.Retry")
	if err != nil || cached.Output != fourth.Output {
		t.Fatal("lost retry output path", cached, err)
	}
}

func TestDecompileRunningCancellationPreservesLogAndReleasesSlot(t *testing.T) {
	rt, task, sample, launches, release := decompileFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	job, err := rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sample.ID, Mode: "full"})
	if err != nil {
		t.Fatal(err)
	}
	awaitLaunch(t, launches)
	cancel()
	if result := awaitDecompile(t, rt, task, job); result.Status != "cancelled" {
		t.Fatal(result)
	}
	if _, err = os.Stat(filepath.Join(task.WorkDirectory, job.Log)); err != nil {
		t.Fatal("discarded partial artifact", err)
	}
	// SIGKILL cannot run the fake script's EXIT trap; remove only its synthetic
	// test mutex before proving the host slot is reusable.
	os.Remove(filepath.Join(filepath.Dir(launches), "active"))
	os.WriteFile(release, []byte("ready"), 0600)
	next, err := rt.startDecompile(context.Background(), task, sample.ID, "test.Next")
	if err != nil {
		t.Fatal(err)
	}
	if result := awaitDecompile(t, rt, task, next); result.Status != "completed" {
		t.Fatal(result)
	}
}
