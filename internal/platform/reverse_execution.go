package platform

import (
	"baiz/internal/device"
	"baiz/internal/host"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func reverseToolResources(tool string) (string, int) {
	switch tool {
	case "dex_index":
		return "light", 64
	case "native_strings":
		return "light", 32
	case "manifest", "apk_signatures":
		return "light", 512
	default:
		return "heavy", 4096
	}
}

func (q *decompileQueue) acquire(ctx context.Context, s *Store, job *decompileJob) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	remove := func() {
		for i, j := range q.waiters {
			if j == job {
				q.waiters = append(q.waiters[:i], q.waiters[i+1:]...)
				return
			}
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			q.mu.Lock()
			remove()
			q.mu.Unlock()
			return err
		}
		s.runtimeLimitsMu.Lock()
		limits, err := s.RuntimeLimits()
		q.mu.Lock()
		if err != nil {
			remove()
			q.mu.Unlock()
			s.runtimeLimitsMu.Unlock()
			return err
		}
		first := false
		for _, j := range q.waiters {
			if j.Lane == job.Lane {
				first = j == job
				break
			}
		}
		available := q.running < limits.ToolConcurrency
		if job.Lane == "light" {
			available = q.runningLight < limits.LightToolConcurrency
		}
		if !q.closed && first && available && q.memoryMiB+job.MemoryMiB <= limits.ToolMemoryMiB {
			if job.Lane == "light" {
				q.runningLight++
			} else {
				q.running++
			}
			q.memoryMiB += job.MemoryMiB
			remove()
			q.mu.Unlock()
			s.runtimeLimitsMu.Unlock()
			return nil
		}
		q.mu.Unlock()
		s.runtimeLimitsMu.Unlock()
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (rt *RuntimeIntegration) runDecompile(ctx context.Context, root, source string, sample Sample, tc Toolchain, binary string, job *decompileJob) {
	q := &rt.decompiler
	defer close(job.done)
	defer func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		for i, j := range q.waiters {
			if j == job {
				q.waiters = append(q.waiters[:i], q.waiters[i+1:]...)
				break
			}
		}
	}()
	finish := func(status string, err error, exit *int) {
		q.mu.Lock()
		defer q.mu.Unlock()
		job.Status, job.UpdatedAt, job.EndedAt, job.ExitCode = status, now(), now(), exit
		if err != nil {
			job.Error = truncateText(err.Error(), 500)
		}
		refreshReverseJob(job, root)
		if e := writeDecompileManifest(root, job); e != nil {
			job.Error = "作业状态写入失败；已有产物保留"
		}
	}
	// Same immutable sample/profile in different tasks shares a producer, but
	// cancellation of a waiting task never cancels another task's process.
	for {
		q.mu.Lock()
		if q.producers == nil {
			q.producers = map[string]chan struct{}{}
		}
		if wait := q.producers[job.ID]; wait != nil {
			q.mu.Unlock()
			select {
			case <-ctx.Done():
				finish("cancelled", ctx.Err(), nil)
				return
			case <-wait:
			}
			continue
		}
		// Goroutine scheduling can reverse request order. Let the earliest
		// queued consumer own production, otherwise a later producer waits
		// behind an earlier consumer that is itself waiting for that producer.
		first := job
		for _, candidate := range q.waiters {
			if candidate.ID == job.ID {
				first = candidate
				break
			}
		}
		if first != job {
			q.mu.Unlock()
			select {
			case <-ctx.Done():
				finish("cancelled", ctx.Err(), nil)
				return
			case <-time.After(10 * time.Millisecond):
			}
			continue
		}
		done := make(chan struct{})
		q.producers[job.ID] = done
		q.mu.Unlock()
		defer func() { q.mu.Lock(); delete(q.producers, job.ID); close(done); q.mu.Unlock() }()
		break
	}
	// Verify the stored input even when a cached result is available.
	f, err := os.Open(source)
	if err != nil {
		finish("failed", err, nil)
		return
	}
	h := sha256.New()
	size, err := io.Copy(h, io.LimitReader(f, sample.Size+1))
	f.Close()
	if err != nil || size != sample.Size || hex.EncodeToString(h.Sum(nil)) != sample.SHA256 {
		finish("failed", fmt.Errorf("样本大小或哈希不匹配"), nil)
		return
	}
	q.mu.Lock()
	cached := *job
	q.mu.Unlock()
	hit := false
	if !job.retry {
		hit, err = rt.restoreReverseCache(ctx, root, sample, &cached)
		if err != nil {
			finish("failed", err, nil)
			return
		}
	}
	if hit {
		q.mu.Lock()
		job.Status, job.CacheHit, job.CacheScope = cached.Status, true, "sample"
		job.Error, job.ErrorKind, job.ExitCode = cached.Error, cached.ErrorKind, cached.ExitCode
		job.Progress, job.ProgressTotal = cached.Progress, cached.ProgressTotal
		job.SourceFile, job.RequestedClass = cached.SourceFile, cached.RequestedClass
		q.mu.Unlock()
		finish(cached.Status, nil, cached.ExitCode)
		return
	}
	if err = q.acquire(ctx, rt.store, job); err != nil {
		finish("cancelled", err, nil)
		return
	}
	defer func() {
		q.mu.Lock()
		if job.Lane == "light" {
			q.runningLight--
		} else {
			q.running--
		}
		q.memoryMiB -= job.MemoryMiB
		q.mu.Unlock()
	}()
	if ctx.Err() != nil {
		finish("cancelled", ctx.Err(), nil)
		return
	}
	base, err := workspaceDir(rt.store.Root, filepath.Join("tools", "reverse-staging"))
	if err != nil {
		finish("failed", err, nil)
		return
	}
	staging, err := os.MkdirTemp(base, "job-"+job.ID[:12]+"-")
	if err != nil {
		finish("failed", err, nil)
		return
	}
	defer os.RemoveAll(staging)
	output := filepath.Join(staging, "output")
	if err = os.Mkdir(output, 0700); err != nil {
		finish("failed", err, nil)
		return
	}
	logPath := filepath.Join(staging, "tool.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		finish("failed", err, nil)
		return
	}
	defer log.Close()
	q.mu.Lock()
	job.Status, job.StartedAt, job.UpdatedAt, job.progressLog = "running", now(), now(), logPath
	err = writeDecompileManifest(root, job)
	q.mu.Unlock()
	if err != nil {
		finish("failed", err, nil)
		return
	}
	// Each profile has a wall-clock bound. Partial files survive timeout/OOM;
	// neither condition automatically replays a full APK decompilation.
	timeout := 10 * time.Minute
	if job.Lane == "light" {
		timeout = 2 * time.Minute
	}
	work, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	code := 0
	if job.Tool == "dex_index" {
		err = writeDEXClassIndex(work, source, output, log)
		if err != nil {
			code = 1
		}
	} else {
		var args []string
		if len(job.Classes) > 0 {
			binary, args, err = rt.batchCommand(tc, binary, source, output, job.Classes)
		} else {
			args, err = reverseToolArgs(source, output, job)
		}
		if err == nil {
			cmd := exec.CommandContext(work, binary, args...)
			cmd.Dir, cmd.Stdout, cmd.Stderr = staging, log, log
			heap := fmt.Sprintf("-Xms64m -Xmx%dm -XX:+ExitOnOutOfMemoryError", job.MemoryMiB)
			cmd.Env = host.SystemEnvironment(withJAVAHome([]string{"PATH=" + toolSearchPath(), "HOME=" + staging, "LANG=" + os.Getenv("LANG"), "JAVA_OPTS=" + heap, "JADX_OPTS=" + heap, "JAVA_TOOL_OPTIONS=-Djava.io.tmpdir=" + strconv.Quote(staging)}, tc.JavaHome))
			if sdk, _ := detectAndroidTools(); sdk != "" {
				cmd.Env = append(cmd.Env, "ANDROID_HOME="+sdk, "ANDROID_SDK_ROOT="+sdk, "APKANALYZER_OPTS=-Dcom.android.sdklib.toolsdir="+strconv.Quote(filepath.Join(sdk, "cmdline-tools", "latest")))
			}
			cmd.WaitDelay = time.Second
			err = host.Run(cmd)
			code = -1
			if cmd.ProcessState != nil {
				code = cmd.ProcessState.ExitCode()
			}
		} else {
			code = -1
		}
	}
	log.Close()
	status := "completed"
	if err != nil {
		status = "partial"
	}
	if ctx.Err() != nil {
		status, err = "cancelled", ctx.Err()
	} else if work.Err() == context.DeadlineExceeded {
		q.mu.Lock()
		job.ErrorKind = "timeout"
		q.mu.Unlock()
		status, err = "partial", fmt.Errorf("作业超时（%s）；保留产物，按缺失类补充", timeout)
	}
	tail := reverseLogTail(logPath)
	if ctx.Err() == nil && (strings.Contains(tail, "OutOfMemoryError") || strings.Contains(tail, "Java heap space")) {
		q.mu.Lock()
		job.ErrorKind = "oom"
		q.mu.Unlock()
		status, err = "partial", fmt.Errorf("Java 堆内存耗尽；保留部分源码，请按 class/classes 定向补充，不要重跑全量")
	}
	if e := materializeReverseOutput(root, job, staging); e != nil {
		status, err = "failed", fmt.Errorf("产物投影失败：%w", e)
	}
	finish(status, err, &code)
	q.mu.Lock()
	snapshot := *job
	q.mu.Unlock()
	rt.publishReverseCache(ctx, staging, sample, snapshot)
}

var reverseProgress = regexp.MustCompile(`(?:progress: ([0-9]+) of ([0-9]+)|BAIZ(?:2)?_PROGRESS ([0-9]+) ([0-9]+))`)

func reverseLogTail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	return reverseLogFileTail(f)
}
func reverseLogFileTail(f *os.File) string {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	b := make([]byte, min(info.Size(), 64<<10))
	n, _ := f.ReadAt(b, max(0, info.Size()-int64(len(b))))
	return string(b[:n])
}
func refreshReverseJob(job *decompileJob, root string) {
	end := time.Now()
	if t, e := time.Parse(time.RFC3339Nano, job.EndedAt); e == nil {
		end = t
	}
	if created, e := time.Parse(time.RFC3339Nano, job.CreatedAt); e == nil {
		job.WaitMS = max(0, end.Sub(created).Milliseconds())
		if started, e := time.Parse(time.RFC3339Nano, job.StartedAt); e == nil {
			job.WaitMS = max(0, started.Sub(created).Milliseconds())
			job.ElapsedMS = max(0, end.Sub(started).Milliseconds())
		}
	}
	path := job.progressLog
	tail := ""
	if path != "" {
		tail = reverseLogTail(path)
	} else if r, e := os.OpenRoot(root); e == nil {
		if f, e := r.Open(job.Log); e == nil {
			tail = reverseLogFileTail(f)
			f.Close()
		}
		r.Close()
	}
	if job.ErrorKind == "" && (job.Status == "partial" || job.Status == "failed") && (strings.Contains(tail, "OutOfMemoryError") || strings.Contains(tail, "Java heap space")) {
		job.ErrorKind = "oom"
		job.Error = "Java 堆内存耗尽；保留部分源码，请按 class/classes 定向补充"
	}
	if matches := reverseProgress.FindAllStringSubmatch(tail, -1); len(matches) > 0 {
		m := matches[len(matches)-1]
		a, b := m[1], m[2]
		if a == "" {
			a, b = m[3], m[4]
		}
		job.Progress, _ = strconv.Atoi(a)
		job.ProgressTotal, _ = strconv.Atoi(b)
	}
}

func reusableTaskClass(root, sampleID, class, profile string) (decompileJob, bool) {
	entries, _ := os.ReadDir(filepath.Join(root, "artifacts", "decompile"))
	if len(entries) > 256 {
		return decompileJob{}, false
	}
	for _, entry := range entries {
		raw, err := readDecompileManifest(root, entry.Name())
		var job decompileJob
		if err != nil || json.Unmarshal(raw, &job) != nil || job.Profile != profile || job.SampleID != sampleID || job.Tool != "jadx" || (job.Status != "completed" && job.Status != "partial") || job.Class != "" && !slices.Contains(job.Classes, class) && job.Class != class {
			continue
		}
		// Reuse only a matching raw class file. An alias or missing source is
		// a coverage gap, never proof that the class does not exist.
		originalClass := job.Class
		job.Class = ""
		full, ok := reusableDecompiledClass(root, job.ID, sampleID, class, &job)
		job.Class = originalClass
		if ok {
			return full, true
		}
	}
	return decompileJob{}, false
}

func (rt *RuntimeIntegration) handleReverseJobs(w http.ResponseWriter, r *http.Request) {
	task, err := rt.store.Task(r.PathValue("id"))
	if err != nil {
		respond(w, 404, nil, err)
		return
	}
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		respond(w, 400, nil, err)
		return
	}
	entries, _ := os.ReadDir(filepath.Join(root, "artifacts", "decompile"))
	jobs := []decompileJob{}
	for _, entry := range entries {
		if len(jobs) >= 256 {
			break
		}
		job, e := rt.decompileStatus(task, entry.Name())
		if e == nil {
			jobs = append(jobs, job)
		}
	}
	slices.SortFunc(jobs, func(a, b decompileJob) int { return strings.Compare(b.UpdatedAt, a.UpdatedAt) })
	// Also show immutable sample facts on historical task pages, without
	// changing their original reports or claiming the device ran that version.
	facts := []TaskSampleIdentity{}
	for _, sampleID := range analysisSampleIDs(task) {
		var sample Sample
		e := rt.store.transaction(func(tx *sql.Tx) error { var e error; sample, e = get[Sample](tx, "sample", sampleID); return e })
		if e != nil {
			continue
		}
		source, e := rt.store.sampleFile(sample)
		if e != nil {
			continue
		}
		identity, e := device.ReadAPKIdentity(source)
		if e == nil {
			facts = append(facts, TaskSampleIdentity{SampleID: sample.ID, SHA256: sample.SHA256, APKIdentity: identity})
		}
	}
	respond(w, 200, map[string]any{"jobs": jobs, "sample_facts": facts}, nil)
}
