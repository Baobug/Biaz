package platform

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"baiz/internal/agent"
	"baiz/internal/agent/contract"
	"baiz/internal/host"
	"github.com/mattn/go-sqlite3"
)

type ReportSnapshotExport struct {
	TaskID     string            `json:"task_id"`
	Directory  string            `json:"directory"`
	Manifest   string            `json:"manifest"`
	Generation *ReportGeneration `json:"report_generation"`
	Files      []TaskReportFile  `json:"files"`
	Detached   bool              `json:"detached"`
}

// ExportTaskReportSnapshot supports an older running host without taking its
// writer lock or opening its database for writes. Only the final files and a
// new report Agent's workspace/session records are written to the task area;
// report metadata remains in the isolated snapshot, not the running host.
func ExportTaskReportSnapshot(ctx context.Context, dataDir, taskID string) (ReportSnapshotExport, error) {
	return exportTaskReportSnapshot(ctx, dataDir, taskID, nil)
}

type reportNarrativeReplay struct {
	SessionID string
	Outputs   []string
}

// Reprint an existing report worker's completed output without another model
// call. The source must be a completed report-writer session of this exact task.
func ReprintTaskReportSnapshot(ctx context.Context, dataDir, taskID, sessionID string) (ReportSnapshotExport, error) {
	if !safeStorageID(sessionID) {
		return ReportSnapshotExport{}, bad("报告会话 ID 无效")
	}
	db, err := sql.Open("sqlite3", host.SQLiteURI(filepath.Join(dataDir, "agent.sqlite"), "mode=ro&_query_only=1"))
	if err != nil {
		return ReportSnapshotExport{}, err
	}
	defer db.Close()
	var raw []byte
	if err = db.QueryRowContext(ctx, "SELECT body FROM agent_sessions WHERE id=?", sessionID).Scan(&raw); err != nil {
		return ReportSnapshotExport{}, err
	}
	var state contract.State
	if err = json.Unmarshal(raw, &state); err != nil {
		return ReportSnapshotExport{}, err
	}
	if state.TaskID != taskID || state.RoleID != reportWriterAgentID || state.Phase != "completed" {
		return ReportSnapshotExport{}, conflict("仅能重排当前任务已完成的报告 Agent 文稿")
	}
	replay := &reportNarrativeReplay{SessionID: sessionID}
	for i := len(state.Messages) - 1; i >= 0; i-- {
		m := state.Messages[i]
		if m.Role == "assistant" && m.Text != "" {
			replay.Outputs = append(replay.Outputs, m.Text)
		}
	}
	return exportTaskReportSnapshot(ctx, dataDir, taskID, func(rt *RuntimeIntegration) { rt.reportReplay = replay })
}

func exportTaskReportSnapshot(ctx context.Context, dataDir, taskID string, configure func(*RuntimeIntegration)) (out ReportSnapshotExport, err error) {
	if !safeStorageID(taskID) {
		return out, bad("任务 ID 无效")
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return out, err
	}
	staging, err := os.MkdirTemp("", "baiz-report-snapshot-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(staging)
	snapshot := filepath.Join(staging, "snapshot.sqlite")
	if err = backupReportDatabase(ctx, filepath.Join(root, "baiz.sqlite"), snapshot); err != nil {
		return out, err
	}
	key, err := os.ReadFile(filepath.Join(root, "secret.key"))
	if err != nil {
		return out, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return out, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return out, err
	}
	db, err := sql.Open("sqlite3", host.SQLiteURI(snapshot, "mode=rw&_busy_timeout=5000&_foreign_keys=on"))
	if err != nil {
		return out, err
	}
	defer db.Close()
	s := &Store{Root: root, db: db, aead: aead}
	// Normal Store transactions also flush task.json exports. This worker must
	// never export its snapshot over the live host's task files. Holding the
	// local export gate suppresses that derived writer, including callbacks.
	s.exportMu.Lock()
	defer s.exportMu.Unlock()
	t, err := s.Task(taskID)
	if err != nil {
		return out, err
	}
	if t.Status != "completed" || t.Mode != "native" {
		return out, conflict("仅为已完成的真实任务生成报告")
	}
	baseline := reportSnapshotTaskHash(t)
	workspace, err := s.taskDirectory(t)
	if err != nil {
		return out, err
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		_, e := get[RuntimeItem](tx, "runtime_agents", "runtime_agents:"+reportWriterAgentID)
		if e != errNotFound {
			return e
		}
		content, e := defaultAsset("agents/report-writer.md")
		if e != nil {
			return e
		}
		return save(tx, "runtime_agents", "runtime_agents:"+reportWriterAgentID, RuntimeItem{ID: reportWriterAgentID, Name: "交付报告撰写员", Role: "specialist", SubagentOnly: true, Enabled: true, Content: content})
	}); err != nil {
		return out, err
	}
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	if configure != nil {
		configure(rt)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return out, err
	}
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, listener.Addr().String())
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	go server.Serve(listener)
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err = rt.generateFinalReport(ctx, taskID, "snapshot-export", newSecretSet(), agent.Spec{}); err != nil {
		return out, err
	}
	current, err := s.Task(taskID)
	if err != nil {
		return out, err
	}
	if current.ReportGeneration == nil {
		return out, fmt.Errorf("报告未生成")
	}
	out = ReportSnapshotExport{TaskID: taskID, Directory: filepath.Join(workspace, "result"), Generation: current.ReportGeneration, Files: []TaskReportFile{}, Detached: true}
	for _, f := range current.ReportFiles {
		if f.Kind == "final" {
			out.Files = append(out.Files, f)
		}
	}
	// A report is an observation of a particular task revision. Refuse to call
	// it current if the owner resumed/changed the task while the model ran.
	source, err := openReportSource(root)
	if err != nil {
		return out, err
	}
	defer source.Close()
	var raw []byte
	if err = source.QueryRowContext(ctx, "SELECT body FROM records WHERE kind='task' AND id=?", taskID).Scan(&raw); err != nil {
		return out, err
	}
	var live Task
	if err = json.Unmarshal(raw, &live); err != nil {
		return out, err
	}
	if reportSnapshotTaskHash(live) != baseline {
		return out, conflict("报告期间任务事实发生变化，文件已保留为历史快照，未标记为最新")
	}
	manifest := filepath.Join("result", "report-manifest_"+current.ReportGeneration.ID+".json")
	out.Manifest = filepath.Join(workspace, manifest)
	raw, _ = json.MarshalIndent(out, "", "  ")
	if err = workspaceWrite(workspace, manifest, raw); err != nil {
		return out, err
	}
	if current.ReportGeneration.Status != "completed" {
		return out, fmt.Errorf("报告 Agent 未完整完成，保留宿主回退文件：%s", current.ReportGeneration.Error)
	}
	return out, nil
}

func reportSnapshotTaskHash(t Task) string {
	raw, _ := json.Marshal(struct {
		Status, Goal, Name, Device, Project string
		Review                              *GoalReview
		Findings                            []Finding
		Evidence                            []Evidence
		Samples                             []TaskSampleIdentity
		Validation                          *ValidationStage
		Attempts                            []ValidationAttempt
		Commands                            []CommandObservation
	}{t.Status, t.Goal, t.Name, t.DeviceSerial, t.ProjectID, t.GoalReview, t.Findings, t.Evidence, t.SampleIdentities, t.Validation, t.ValidationAttempts, t.Commands})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func openReportSource(root string) (*sql.DB, error) {
	return sql.Open("sqlite3", host.SQLiteURI(filepath.Join(root, "baiz.sqlite"), "mode=ro&_query_only=1&_busy_timeout=5000"))
}
func backupReportDatabase(ctx context.Context, sourcePath, destination string) error {
	source, err := sql.Open("sqlite3", host.SQLiteURI(sourcePath, "mode=ro&_query_only=1&_busy_timeout=5000"))
	if err != nil {
		return err
	}
	defer source.Close()
	f, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	f.Close()
	dest, err := sql.Open("sqlite3", host.SQLiteURI(destination, "mode=rw"))
	if err != nil {
		return err
	}
	defer dest.Close()
	src, err := source.Conn(ctx)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := dest.Conn(ctx)
	if err != nil {
		return err
	}
	defer dst.Close()
	return dst.Raw(func(d any) error {
		return src.Raw(func(s any) (err error) {
			backup, err := d.(*sqlite3.SQLiteConn).Backup("main", s.(*sqlite3.SQLiteConn), "main")
			if err != nil {
				return err
			}
			defer func() {
				closeErr := backup.Finish()
				if err == nil {
					err = closeErr
				}
			}()
			for {
				if err := ctx.Err(); err != nil {
					return err
				}
				done, err := backup.Step(128)
				if err != nil {
					return err
				}
				if done {
					return nil
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(10 * time.Millisecond):
				}
			}
		})
	})
}
