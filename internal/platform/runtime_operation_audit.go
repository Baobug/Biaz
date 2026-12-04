package platform

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"baiz/internal/agent"
)

func (rt *RuntimeIntegration) recordNativeOperation(task Task, run RuntimeRun, op agent.OperationObservation, secrets *secretSet) error {
	// A legacy item without an ID cannot be safely paired across notifications.
	if op.ID == "" {
		return nil
	}
	key := auditStableID("native", task.ID, run.ID, op.ThreadID, op.ID)
	if op.Type == "commandExecution" {
		key = auditStableID("command", task.ID, run.ID, op.ThreadID, op.ID)
	}
	return rt.store.transaction(func(tx *sql.Tx) error {
		entry := OperationAudit{ID: key, Time: now(), Actor: "ai", Source: "native", Action: op.Type, Summary: map[string]string{"commandExecution": "执行命令", "mcpToolCall": "调用 MCP 工具", "dynamicToolCall": "调用动态工具", "fileChange": "修改工作区文件", "webSearch": "检索网页"}[op.Type], Status: "running", ProjectID: task.ProjectID, TaskID: task.ID, TaskName: task.Name, RunID: run.ID, QueueID: run.QueueID, Module: run.Module, Details: map[string]any{"item_id": op.ID, "thread_id": op.ThreadID, "command": op.Command, "cwd": op.CWD, "server": op.Server, "tool": op.Tool}}
		var old OperationAudit
		var raw []byte
		if err := tx.QueryRow("SELECT body FROM operation_audit WHERE id=?", key).Scan(&raw); err == nil {
			if err = json.Unmarshal(raw, &old); err != nil {
				return err
			}
			if old.Status != "running" {
				return nil
			}
			entry.Time = old.Time
			for key, value := range old.Details {
				if current, ok := entry.Details[key]; !ok || current == "" {
					entry.Details[key] = value
				}
			}
		} else if err != sql.ErrNoRows {
			return err
		}
		if len(op.Arguments) > 0 {
			var args any
			if json.Unmarshal(op.Arguments, &args) == nil {
				if strings.HasSuffix(op.Tool, "device_ui_action") {
					if fields, ok := args.(map[string]any); ok {
						describeUIInput(fields)
					}
				}
				entry.Details["arguments"] = args
			}
		}
		if len(op.Changes) > 0 {
			var changes []struct {
				Path string          `json:"path"`
				Kind json.RawMessage `json:"kind"`
			}
			if json.Unmarshal(op.Changes, &changes) == nil {
				files := []any{}
				for _, change := range changes {
					if len(files) >= 100 {
						break
					}
					var kind any
					_ = json.Unmarshal(change.Kind, &kind)
					files = append(files, map[string]any{"path": change.Path, "kind": kind})
				}
				entry.Details["files"] = files
			}
		}
		if len(op.Error) > 0 && string(op.Error) != "null" {
			var problem any
			if json.Unmarshal(op.Error, &problem) == nil {
				entry.Details["error"] = problem
			}
		}
		if op.Phase == "completed" {
			entry.Details["start_time_unknown"] = old.ID == ""
			entry.Status = "success"
			if op.Status == "failed" || op.Status == "cancelled" {
				entry.Status = "failure"
			}
			entry.FinishedAt = now()
			start, _ := time.Parse(time.RFC3339Nano, entry.Time)
			end, _ := time.Parse(time.RFC3339Nano, entry.FinishedAt)
			entry.DurationMS = max(0, end.Sub(start).Milliseconds())
		}
		if op.Tool == "skill_read" && op.Phase == "completed" && op.Status == "completed" {
			var args struct{ ID string }
			if json.Unmarshal(op.Arguments, &args) == nil {
				current, err := get[Task](tx, "task", task.ID)
				if err != nil {
					return err
				}
				if bundle := runtimeForModule(current, run.Module); bundle != nil {
					for _, skill := range bundle.Skills {
						if skill.ID == args.ID {
							putCapabilityUse(&current, CapabilityUse{ID: key, Kind: "skill", CapabilityID: skill.ID, Name: skill.Name, Module: run.Module, RunID: run.ID, ThreadID: op.ThreadID, Status: "loaded", Source: "native_skill_read"})
							if err = save(tx, "task", current.ID, current); err != nil {
								return err
							}
							break
						}
					}
				}
			}
		}
		return writeOperationAuditTx(tx, entry)
	})
}

func describeUIInput(fields map[string]any) {
	if value, ok := fields["text"].(string); ok {
		fields["input_chars"] = len([]rune(value))
	}
}
