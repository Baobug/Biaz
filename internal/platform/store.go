package platform

import (
	"baiz/internal/host"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	_ "github.com/mattn/go-sqlite3"
)

type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }
func bad(message string) error { return &Error{400, message} }

var errNotFound = &Error{404, "记录不存在"}

type Store struct {
	prepareTaskDelete func(context.Context, string) error
	runtimeLimits     atomic.Pointer[RuntimeLimits]
	runtimeLimitsMu   sync.Mutex
	taskDeleteMu      sync.Mutex
	reportOrigin      string
	replayActive      map[string]bool
	exportMu          sync.Mutex
	mu                sync.Mutex
	db                *sql.DB
	aead              cipher.AEAD
	Root              string
	lock              *os.File
	closeOnce         sync.Once
	runtimeActive     map[string]runtimeReservation
}

func id(prefix string) string {
	b := make([]byte, 12)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return prefix + "_" + hex.EncodeToString(b)
}
func Open(root string) (*Store, error) {
	absolute, e := filepath.Abs(root)
	if e != nil {
		return nil, e
	}
	if e = os.MkdirAll(absolute, 0700); e != nil {
		return nil, e
	}
	lock, e := os.OpenFile(filepath.Join(absolute, "baiz.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = host.TryLock(lock); e != nil {
		lock.Close()
		return nil, fmt.Errorf("数据目录已被其他 Baiz 进程使用: %w", e)
	}
	cleanup := func() { host.Unlock(lock); lock.Close() }
	keyPath := filepath.Join(absolute, "secret.key")
	key, e := os.ReadFile(keyPath)
	if errors.Is(e, os.ErrNotExist) {
		if info, statErr := os.Stat(filepath.Join(absolute, "baiz.sqlite")); statErr == nil && info.Size() > 0 {
			cleanup()
			return nil, fmt.Errorf("已有数据库但 secret.key 缺失；为避免永久丢失凭证，拒绝生成替代密钥。请恢复原密钥")
		}
		key = make([]byte, 32)
		if _, e = rand.Read(key); e != nil {
			cleanup()
			return nil, e
		}
		var f *os.File
		f, e = os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e == nil {
			_, e = f.Write(key)
			if e == nil {
				e = f.Sync()
			}
			closeErr := f.Close()
			if e == nil {
				e = closeErr
			}
		}
	}
	if e != nil {
		cleanup()
		return nil, e
	}
	if len(key) != 32 {
		cleanup()
		return nil, fmt.Errorf("secret.key 长度无效，不能解密已保存凭证")
	}
	if e = os.Chmod(keyPath, 0600); e != nil {
		cleanup()
		return nil, e
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		cleanup()
		return nil, e
	}
	aead, e := cipher.NewGCM(block)
	if e != nil {
		cleanup()
		return nil, e
	}
	dbPath := filepath.Join(absolute, "baiz.sqlite")
	dbFile, e := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		cleanup()
		return nil, e
	}
	dbFile.Close()
	if e = os.Chmod(dbPath, 0600); e != nil {
		cleanup()
		return nil, e
	}
	db, e := sql.Open("sqlite3", host.SQLiteURI(dbPath, "_journal_mode=WAL&_synchronous=FULL&_foreign_keys=on&_busy_timeout=5000"))
	if e != nil {
		cleanup()
		return nil, e
	}
	db.SetMaxOpenConns(1)
	_, e = db.Exec(`CREATE TABLE IF NOT EXISTS records (id TEXT PRIMARY KEY, kind TEXT NOT NULL, body BLOB NOT NULL); CREATE INDEX IF NOT EXISTS records_kind ON records(kind); CREATE TABLE IF NOT EXISTS intelligence (id TEXT PRIMARY KEY, body BLOB NOT NULL, ciphertext BLOB); PRAGMA user_version=1;`)
	if e != nil {
		db.Close()
		cleanup()
		return nil, e
	}
	s := &Store{db: db, aead: aead, Root: absolute, lock: lock}
	if e = s.initTokenUsage(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.initWorkDirectories(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.initOperationAudit(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.initTraffic(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.initEndpoints(); e != nil {
		s.Close()
		return nil, e
	}
	if _, e = db.Exec("UPDATE traffic SET state='interrupted' WHERE state='running'"); e != nil {
		s.Close()
		return nil, e
	}
	if _, e = db.Exec(`UPDATE records SET body=json_set(body,'$.status','uncertain','$.error','宿主中断，动作结果未知；重新观察界面，不自动重放','$.finished_at',?) WHERE kind='device_ui_action' AND json_extract(body,'$.status')='running'`, now()); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.transaction(func(tx *sql.Tx) error {
		rows, e := list[TrafficCapture](tx, "traffic_capture")
		if e != nil {
			return e
		}
		for _, c := range rows {
			if c.Status == "running" {
				c.Status = "interrupted"
				c.UpdatedAt = now()
				c.Error = "服务中断，捕获已停止；后续运行创建新的采集批次"
				if e = save(tx, "traffic_capture", c.ID, c); e != nil {
					return e
				}
			}
		}
		return nil
	}); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.validateSecrets(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.validateRuntimeSecrets(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.migrateOwnership(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.removeLegacyProjectArchive(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.transaction(func(tx *sql.Tx) error {
		runs, e := list[RuntimeRun](tx, "runtime_run")
		if e != nil {
			return e
		}
		for _, v := range runs {
			if v.Status == "running" {
				v.Status = "interrupted"
				v.UpdatedAt = now()
				v.Error = "服务中断，恢复时续接原线程"
				if e = save(tx, "runtime_run", v.ID, v); e != nil {
					return e
				}
			}
		}
		return nil
	}); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.recoverTaskExecutionTimes(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.recoverGoalAcceptance(); e != nil {
		s.Close()
		return nil, e
	}
	if e = s.recoverTasks(); e != nil {
		s.Close()
		return nil, e
	}
	s.recoverTaskDeletions()
	s.recoverTokenUsage()
	s.recoverCapabilityHistory()

	return s, nil
}
func (s *Store) Close() error {
	var e error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		e = s.db.Close()
		host.Unlock(s.lock)
		s.lock.Close()
	})
	return e
}
func (s *Store) transaction(fn func(*sql.Tx) error) error {
	err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = fn(tx); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err == nil {
		s.flushTaskFileExports()
	}
	return err
}
func save(tx *sql.Tx, kind, recordID string, value any) error {
	b, e := json.Marshal(value)
	if e != nil {
		return e
	}
	if kind == "task" {
		var status string
		err := tx.QueryRow("SELECT coalesce(json_extract(body,'$.status'),'') FROM records WHERE kind='task' AND id=?", recordID).Scan(&status)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if status == "deleting" {
			var next struct {
				Status string `json:"status"`
			}
			if err = json.Unmarshal(b, &next); err != nil {
				return err
			}
			if next.Status != "deleting" {
				return &Error{409, "任务正在删除，不能恢复或写入旧快照"}
			}
		}
	}
	if e = auditMutationTx(tx, kind, recordID, b); e != nil {
		return e
	}
	_, e = tx.Exec("INSERT INTO records(id,kind,body) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body WHERE kind=excluded.kind", recordID, kind, b)
	if e == nil {
		e = queueTaskFileExportTx(tx, kind, b)
	}
	return e
}
func get[T any](tx *sql.Tx, kind, recordID string) (T, error) {
	var out T
	var b []byte
	e := tx.QueryRow("SELECT body FROM records WHERE id=? AND kind=?", recordID, kind).Scan(&b)
	if errors.Is(e, sql.ErrNoRows) {
		return out, errNotFound
	}
	if e != nil {
		return out, e
	}
	e = json.Unmarshal(b, &out)
	return out, e
}
func list[T any](tx *sql.Tx, kind string) ([]T, error) {
	out := []T{}
	rows, e := tx.Query("SELECT body FROM records WHERE kind=? ORDER BY rowid DESC", kind)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		var record T
		if e = rows.Scan(&b); e != nil {
			return out, e
		}
		if e = json.Unmarshal(b, &record); e != nil {
			return out, e
		}
		out = append(out, record)
	}
	return out, rows.Err()
}
func (s *Store) State() (State, error) {
	return s.scopedState("", "")
}

func (s *Store) scopedState(projectID, taskID string) (State, error) {
	result := State{Mode: "simulation", Projects: []Project{}, Tasks: []Task{}, Intelligence: []Intelligence{}, Knowledge: []Knowledge{}, Samples: []Sample{}, Devices: []any{}, Activity: []Event{}}
	e := s.transaction(func(tx *sql.Tx) error {
		var e error
		if result.Projects, e = list[Project](tx, "project"); e != nil {
			return e
		}
		if result.Tasks, e = scopedTasks(tx, projectID, taskID); e != nil {
			return e
		}
		if taskID != "" {
			if len(result.Tasks) == 0 {
				return errNotFound
			}
			if projectID != "" && result.Tasks[0].ProjectID != projectID {
				return &Error{403, "任务不属于当前项目"}
			}
			projectID = result.Tasks[0].ProjectID
		}
		if projectID != "" {
			found := false
			for _, p := range result.Projects {
				found = found || p.ID == projectID
			}
			if !found {
				return errNotFound
			}
		}
		if result.TaskCatalog, e = taskCatalog(tx, projectID); e != nil {
			return e
		}
		if e = setModuleQueueTaskPositions(tx, result.Tasks); e != nil {
			return e
		}
		registered, e := list[map[string]any](tx, "device")
		if e != nil {
			return e
		}
		for _, device := range registered {
			result.Devices = append(result.Devices, device)
		}
		if result.Knowledge, e = list[Knowledge](tx, "knowledge"); e != nil {
			return e
		}
		if result.Samples, e = list[Sample](tx, "sample"); e != nil {
			return e
		}
		if result.Intelligence, e = s.scopedIntelRecords(tx, projectID, taskID); e != nil {
			return e
		}

		for _, task := range result.Tasks {
			result.Activity = append(result.Activity, task.Events...)
		}
		sortEvents(result.Activity)
		if len(result.Activity) > 80 {
			result.Activity = result.Activity[:80]
		}
		return nil
	})
	return result, e
}
func (s *Store) CreateProject(name, description string, scope []string) (Project, error) {
	return s.createProject(name, description, scope, "")
}
func (s *Store) createProject(name, description string, scope []string, serial string) (Project, error) {
	var out Project
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return out, bad("项目名称必填且最多 200 字节")
	}
	if len(description) > 8000 {
		return out, bad("项目描述过长")
	}
	if len(scope) > 100 {
		return out, bad("授权范围最多 100 项，留空表示项目内不额外限制目标")
	}
	clean := []string{}
	seen := map[string]bool{}
	for _, raw := range scope {
		raw = strings.TrimSpace(raw)
		if _, e := parseTarget(raw, true); e != nil {
			return out, bad(e.Error())
		}
		if !seen[raw] {
			clean = append(clean, raw)
			seen[raw] = true
		}
	}
	out = Project{ID: id("project"), Name: name, Description: description, Scope: clean, CreatedAt: now()}
	out.DeviceSerial = serial
	e := s.transaction(func(tx *sql.Tx) error {
		if serial != "" {
			if e := requireDeviceTx(tx, serial); e != nil {
				return e
			}
		}
		root, err := s.workRootTx(tx)
		if err != nil {
			return err
		}
		out.StorageRoot = root
		if !safeStorageID(out.ID) {
			return bad("项目标识无效")
		}
		if err = requireStorageDirectory(root); err != nil {
			return err
		}
		out.WorkDirectory, err = workspaceDir(root, filepath.Join("workspaces", out.ID))
		if err != nil {
			return err
		}
		return save(tx, "project", out.ID, out)
	})
	return out, e
}
func (s *Store) Task(taskID string) (Task, error) {
	var out Task
	e := s.transaction(func(tx *sql.Tx) error { var e error; out, e = taskWithQueuePosition(tx, taskID); return e })
	return out, e
}
func (s *Store) putIntel(tx *sql.Tx, item Intelligence, raw string) error {
	var ciphertext []byte
	if item.Encrypted || item.Masked || secretType(item.Type) {
		nonce := make([]byte, s.aead.NonceSize())
		if _, e := io.ReadFull(rand.Reader, nonce); e != nil {
			return e
		}
		item.Value = raw
		item.Masked = false
		item.Encrypted = true
		payload, e := json.Marshal(item)
		if e != nil {
			return e
		}
		ciphertext = s.aead.Seal(nonce, nonce, append([]byte(intelEnvelope), payload...), []byte(item.ID+":"+item.ProjectID+":"+item.TaskID))
		item = Intelligence{ID: item.ID, ProjectID: item.ProjectID, TaskID: item.TaskID, Type: item.Type, Encrypted: true, ScopeStatus: item.ScopeStatus, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt}
	}
	b, e := json.Marshal(item)
	if e != nil {
		return e
	}
	_, e = tx.Exec("INSERT INTO intelligence(id,body,ciphertext) VALUES(?,?,?)", item.ID, b, ciphertext)
	return e
}
func secretType(kind string) bool {
	switch strings.ToLower(kind) {
	case "secret", "credential", "aksk", "token", "password", "cookie", "session", "access_key", "private_key", "connection_string":
		return true
	}
	return false
}
func (s *Store) AddSample(sample Sample) error {
	return s.transaction(func(tx *sql.Tx) error {
		if sample.ProjectID != "" {
			if _, _, e := contextInTx(tx, sample.ProjectID, sample.TaskID, true); e != nil {
				return e
			}
		}
		return save(tx, "sample", sample.ID, sample)
	})
}

// Verify the key against existing secrets before accepting work after a restart.
func (s *Store) validateSecrets() error {
	return s.transaction(func(tx *sql.Tx) error {
		rows, e := tx.Query("SELECT body,ciphertext FROM intelligence WHERE ciphertext IS NOT NULL")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var body, sealed []byte
			if e = rows.Scan(&body, &sealed); e != nil {
				return e
			}
			var item Intelligence
			if e = json.Unmarshal(body, &item); e != nil {
				return e
			}
			if len(sealed) < s.aead.NonceSize() {
				return fmt.Errorf("加密情报损坏，无法启动")
			}
			nonce := sealed[:s.aead.NonceSize()]
			if _, e = s.aead.Open(nil, nonce, sealed[s.aead.NonceSize():], []byte(item.ID+":"+item.ProjectID+":"+item.TaskID)); e != nil {
				return fmt.Errorf("secret.key 与已保存凭证不匹配或密文损坏，拒绝启动")
			}
		}
		return rows.Err()
	})
}
