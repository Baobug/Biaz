package platform

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// All offline reverse tools share a host queue, independent of agent threads.
// The legacy decompile API remains a JADX profile of the same queue.
type decompileQueue struct {
	mu           sync.Mutex
	cacheMu      sync.Mutex
	jobs         map[string]*decompileJob
	running      int
	runningLight int
	memoryMiB    int
	producers    map[string]chan struct{}
	waiters      []*decompileJob
	closed       bool
}

type decompileJob struct {
	CacheHit       bool     `json:"cache_hit,omitempty"`
	CacheScope     string   `json:"cache_scope,omitempty"`
	SourceFile     string   `json:"source_file,omitempty"`
	RequestedClass string   `json:"requested_class,omitempty"`
	Tool           string   `json:"tool,omitempty"`
	Member         string   `json:"member,omitempty"`
	ID             string   `json:"id"`
	SampleID       string   `json:"sample_id"`
	Class          string   `json:"class,omitempty"`
	Classes        []string `json:"classes,omitempty"`
	Lane           string   `json:"lane,omitempty"`
	MemoryMiB      int      `json:"memory_mib,omitempty"`
	Profile        string   `json:"profile,omitempty"`
	CreatedAt      string   `json:"created_at,omitempty"`
	StartedAt      string   `json:"started_at,omitempty"`
	EndedAt        string   `json:"ended_at,omitempty"`
	WaitMS         int64    `json:"wait_ms,omitempty"`
	ElapsedMS      int64    `json:"elapsed_ms,omitempty"`
	Progress       int      `json:"progress,omitempty"`
	ProgressTotal  int      `json:"progress_total,omitempty"`
	ErrorKind      string   `json:"error_kind,omitempty"`
	Recommendation string   `json:"recommendation,omitempty"`
	Status         string   `json:"status"`
	Output         string   `json:"output_directory"`
	Log            string   `json:"log_file"`
	Error          string   `json:"error,omitempty"`
	ExitCode       *int     `json:"exit_code,omitempty"`
	UpdatedAt      string   `json:"updated_at"`
	done           chan struct{}
	cancel         context.CancelFunc
	progressLog    string
	retry          bool
}

var decompileClass = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(\.[A-Za-z_$][A-Za-z0-9_$]*)*$`)

func (rt *RuntimeIntegration) registerDecompileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/{id}/reverse-jobs", rt.handleReverseJobs)
	mux.HandleFunc("POST /api/internal/android/deeplinks", rt.handleDeepLinks)
	for _, action := range []string{"start", "status"} {
		mux.HandleFunc("POST /api/internal/decompile/"+action, rt.handleDecompile)
	}
	mux.HandleFunc("POST /api/internal/reverse/start", rt.handleReverseTool)
	mux.HandleFunc("POST /api/internal/reverse/status", rt.handleReverseTool)
}

func (rt *RuntimeIntegration) handleReverseTool(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		reverseToolRequest
		ID string `json:"id"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	task, err := rt.store.Task(session.taskID)
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/status") {
		value, err := rt.decompileStatus(task, body.ID)
		respond(w, 200, value, err)
		return
	}
	session.mu.Lock()
	ctx := session.context
	session.mu.Unlock()
	if ctx == nil {
		respond(w, 409, nil, bad("运行上下文不可用"))
		return
	}
	value, err := rt.startReverseTool(ctx, task, body.reverseToolRequest)
	respond(w, 200, value, err)
}

func (rt *RuntimeIntegration) handleDecompile(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		reverseToolRequest
		ID string `json:"id"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	task, err := rt.store.Task(session.taskID)
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/status") {
		value, err := rt.decompileStatus(task, body.ID)
		respond(w, 200, value, err)
		return
	}
	session.mu.Lock()
	ctx := session.context
	session.mu.Unlock()
	if ctx == nil {
		respond(w, 409, nil, bad("运行上下文不可用"))
		return
	}
	body.Tool = "jadx"
	value, err := rt.startReverseTool(ctx, task, body.reverseToolRequest)
	respond(w, 200, value, err)
}

func (rt *RuntimeIntegration) startDecompile(ctx context.Context, task Task, sampleID, class string, retry ...bool) (decompileJob, error) {
	return rt.startReverseTool(ctx, task, reverseToolRequest{Tool: "jadx", SampleID: sampleID, Class: class, Retry: len(retry) > 0 && retry[0]})
}

func (rt *RuntimeIntegration) startReverseTool(ctx context.Context, task Task, request reverseToolRequest) (decompileJob, error) {
	var err error
	request, err = normalizeReverseRequest(request)
	if err != nil {
		return decompileJob{}, err
	}
	sampleID, class := request.SampleID, request.Class
	if ctx.Err() != nil {
		return decompileJob{}, ctx.Err()
	}
	if task.Status != "running" {
		return decompileJob{}, &Error{409, "任务未在运行"}
	}
	if !slices.Contains(analysisSampleIDs(task), sampleID) {
		return decompileJob{}, bad("只允许当前任务关联的样本")
	}
	tc := rt.Toolchain()
	binary, err := reverseToolBinary(tc, request)
	if err != nil {
		return decompileJob{}, err
	}
	if request.Tool == "jadx" && len(request.Classes) > 0 && len(jadxLibraries(binary)) == 0 {
		return decompileJob{}, bad("当前 JADX 安装没有可用 API JAR；请使用 class 单类请求")
	}
	var sample Sample
	if err := rt.store.transaction(func(tx *sql.Tx) error { var err error; sample, err = get[Sample](tx, "sample", sampleID); return err }); err != nil {
		return decompileJob{}, err
	}
	source, err := rt.store.sampleFile(sample)
	if err != nil {
		return decompileJob{}, err
	}
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		return decompileJob{}, err
	}
	// Include tool identity and every execution option in the persistent cache key.
	toolIdentity := reverseToolIdentity(binary, tc)
	options := "no-res,j4,xmx4g,v2\x00" + class + "\x00" + strings.Join(request.Classes, "\x00")
	if request.Tool != "jadx" {
		options = request.Tool + "\x00" + request.Member + "\x00profile-v2"
	}
	helperHash := sha256.Sum256(jadxBatchSource)
	profileHash := sha256.Sum256([]byte(toolIdentity + "\x00" + tc.JavaHome + "\x00v2\x00" + hex.EncodeToString(helperHash[:])))
	profile := hex.EncodeToString(profileHash[:])
	options += "\x00" + profile
	hash := sha256.Sum256([]byte(sample.SHA256 + "\x00" + toolIdentity + "\x00" + tc.JavaHome + "\x00" + options))
	id := hex.EncodeToString(hash[:])
	key := root + ":" + id
	q := &rt.decompiler
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return decompileJob{}, bad("运行时已关闭")
	}
	if q.jobs == nil {
		q.jobs = map[string]*decompileJob{}
	}
	retryClass := request.Retry
	if retryClass && request.Tool == "jadx" && class == "" && len(request.Classes) == 0 {
		return decompileJob{}, bad("全量作业不自动重跑；请复用产物，按缺失类补充")
	}
	if job := q.jobs[key]; job != nil && (!retryClass || job.Status == "queued" || job.Status == "running" || job.Status == "completed") {
		cached := *job
		cached.CacheHit = true
		cached.CacheScope = "task"
		return cached, nil
	}
	if request.Tool == "jadx" && class != "" && !retryClass {
		fullHash := sha256.Sum256([]byte(sample.SHA256 + "\x00" + toolIdentity + "\x00" + tc.JavaHome + "\x00no-res,j4,xmx4g,v2\x00\x00\x00" + profile))
		fullID := hex.EncodeToString(fullHash[:])
		if reused, ok := reusableDecompiledClass(root, fullID, sampleID, class, q.jobs[root+":"+fullID]); ok {
			return reused, nil
		}
		if reused, ok := reusableTaskClass(root, sampleID, class, profile); ok {
			return reused, nil
		}
	}
	pending := 0
	for _, job := range q.jobs {
		if job.Status == "queued" || job.Status == "running" {
			pending++
		}
	}
	if pending >= 16 {
		return decompileJob{}, &Error{429, "反编译队列已满，请复用已有作业"}
	}
	if len(q.jobs) >= 64 {
		for key, job := range q.jobs {
			if job.Status != "queued" && job.Status != "running" {
				delete(q.jobs, key)
			}
		}
	}
	dir := filepath.Join("artifacts", "decompile", id)
	if _, err := workspaceDir(root, dir); err != nil {
		return decompileJob{}, err
	}
	// A previous process may have been interrupted. Retain its partial output;
	// an explicit class request can supplement it without another full pass.
	var previous decompileJob
	if raw, e := readDecompileManifest(root, id); e == nil && json.Unmarshal(raw, &previous) == nil && previous.ID == id && (!retryClass || previous.Status == "completed") {
		previous.SampleID, previous.Class = sampleID, class
		previous.Tool, previous.Member = request.Tool, request.Member
		for _, path := range []string{previous.Output, previous.Log} {
			clean := filepath.Clean(path)
			if filepath.IsAbs(clean) || clean != path || !strings.HasPrefix(clean, dir+string(filepath.Separator)) {
				return decompileJob{}, bad("作业产物路径无效")
			}
		}
		if previous.Status == "queued" || previous.Status == "running" {
			previous.Status = "interrupted"
			previous.Error = "上轮作业中断；保留部分产物，按缺失类补充"
		}
		q.jobs[key] = &previous
		cached := previous
		cached.CacheHit = true
		cached.CacheScope = "task"
		return cached, nil
	}
	if retryClass {
		dir = filepath.Join(dir, idForDecompileAttempt())
	}
	logName := "jadx.log"
	if request.Tool != "jadx" {
		logName = "tool.log"
	}
	lane, memory := reverseToolResources(request.Tool)
	job := &decompileJob{Tool: request.Tool, Member: request.Member, ID: id, SampleID: sampleID, Class: class, Classes: request.Classes, Lane: lane, MemoryMiB: memory, CreatedAt: now(), Status: "queued", Output: filepath.Join(dir, "output"), Log: filepath.Join(dir, logName), UpdatedAt: now(), done: make(chan struct{})}
	job.Profile, job.retry = profile, retryClass
	if request.Tool == "dex_index" {
		job.Recommendation = "轻量类→DEX索引位于 output/classes.tsv；按调用链选择 class 或 classes（最多32个）定向反编译，全量需 mode:full。"
	}
	if err := writeDecompileManifest(root, job); err != nil {
		return decompileJob{}, err
	}
	q.jobs[key] = job
	q.waiters = append(q.waiters, job)
	jobCtx, cancel := context.WithCancel(ctx)
	job.cancel = cancel
	go func() { defer cancel(); rt.runDecompile(jobCtx, root, source, sample, tc, binary, job) }()
	return *job, nil
}

// A class request need not start another JVM when the same tool/profile's
// finished full pass already produced that class. A partial pass keeps its
// original error/exit code; source availability does not prove method quality.
// Explicit retry bypasses this path to repair an unreadable/decompiled stub.
func reusableDecompiledClass(root, fullID, sampleID, class string, live *decompileJob) (decompileJob, bool) {
	var full decompileJob
	if live != nil {
		full = *live
	} else {
		raw, err := readDecompileManifest(root, fullID)
		if err != nil || json.Unmarshal(raw, &full) != nil {
			return decompileJob{}, false
		}
	}
	if full.ID != fullID || full.SampleID != sampleID || full.Class != "" || full.Tool != "jadx" || full.Status == "running" || full.Status == "queued" {
		return decompileJob{}, false
	}
	dir := filepath.Join("artifacts", "decompile", fullID) + string(filepath.Separator)
	for _, path := range []string{full.Output, full.Log} {
		if filepath.IsAbs(path) || filepath.Clean(path) != path || !strings.HasPrefix(path, dir) {
			return decompileJob{}, false
		}
	}
	source := filepath.Join(full.Output, "sources", strings.ReplaceAll(class, ".", string(filepath.Separator))+".java")
	r, err := os.OpenRoot(root)
	if err != nil {
		return decompileJob{}, false
	}
	defer r.Close()
	info, err := r.Lstat(source)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return decompileJob{}, false
	}
	f, err := r.Open(source)
	if err != nil {
		return decompileJob{}, false
	}
	f.Close()
	full.CacheHit, full.SourceFile, full.RequestedClass = true, source, class
	return full, true
}

func idForDecompileAttempt() string { return id("attempt") }

func (q *decompileQueue) close() {
	q.mu.Lock()
	q.closed = true
	done := []chan struct{}{}
	for _, job := range q.jobs {
		if job.cancel != nil {
			job.cancel()
		}
		if job.done != nil {
			done = append(done, job.done)
		}
	}
	q.mu.Unlock()
	for _, ch := range done {
		<-ch
	}
}

func readDecompileManifest(root, id string) ([]byte, error) {
	if len(id) != 64 {
		return nil, bad("作业 ID 无效")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return nil, bad("作业 ID 无效")
	}
	// Status reads must neither create directories nor follow links supplied
	// by a prior agent turn.
	dir := root
	for _, part := range []string{"artifacts", "decompile", id} {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return nil, errNotFound
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, bad("作业目录无效")
		}
	}
	path := filepath.Join(dir, "job.json")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16384 {
		return nil, bad("作业记录无效")
	}
	return os.ReadFile(path)
}

func writeDecompileManifest(root string, job *decompileJob) error {
	raw, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	return workspaceWrite(root, filepath.Join("artifacts", "decompile", job.ID, "job.json"), raw)
}

func (rt *RuntimeIntegration) decompileStatus(task Task, id string) (decompileJob, error) {
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		return decompileJob{}, err
	}
	q := &rt.decompiler
	q.mu.Lock()
	defer q.mu.Unlock()
	if job := q.jobs[root+":"+id]; job != nil {
		value := *job
		refreshReverseJob(&value, root)
		return value, nil
	}
	raw, err := readDecompileManifest(root, id)
	if err != nil {
		return decompileJob{}, err
	}
	var job decompileJob
	err = json.Unmarshal(raw, &job)
	if err != nil {
		return job, err
	}
	prefix := filepath.Join("artifacts", "decompile", id) + string(filepath.Separator)
	if job.ID != id {
		return decompileJob{}, bad("作业标识不匹配")
	}
	for _, path := range []string{job.Log, job.Output} {
		if filepath.IsAbs(path) || filepath.Clean(path) != path || !strings.HasPrefix(path, prefix) {
			return decompileJob{}, bad("作业产物路径无效")
		}
	}
	if job.Status == "running" || job.Status == "queued" {
		job.Status = "interrupted"
	}
	refreshReverseJob(&job, root)
	return job, err
}
