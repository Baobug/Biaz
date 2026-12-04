package platform

import (
	"baiz/internal/guard"
	"baiz/internal/localtime"
	"bufio"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type GuardAuditEntryView struct {
	Time             string             `json:"time"`
	ProjectID        string             `json:"project_id"`
	ProjectName      string             `json:"project_name"`
	TaskID           string             `json:"task_id"`
	TaskName         string             `json:"task_name"`
	QueueID          string             `json:"queue_id"`
	RunID            string             `json:"run_id"`
	Module           string             `json:"module"`
	Kind             string             `json:"kind"`
	Command          string             `json:"command,omitempty"`
	CWD              string             `json:"cwd,omitempty"`
	Allowed          bool               `json:"allowed"`
	Category         string             `json:"category,omitempty"`
	Rule             string             `json:"rule,omitempty"`
	Reason           string             `json:"reason,omitempty"`
	Reviewed         bool               `json:"reviewed"`
	JudgeReason      string             `json:"judge_reason,omitempty"`
	CommandSHA256    string             `json:"command_sha256,omitempty"`
	CommandBytes     int                `json:"command_bytes,omitempty"`
	CommandTruncated bool               `json:"command_truncated,omitempty"`
	ReviewCount      int                `json:"review_count,omitempty"`
	Scripts          []guardScriptAudit `json:"scripts,omitempty"`
	CommandReview    *guard.Decision    `json:"command_review,omitempty"`
}

type GuardAuditState struct {
	Entries  []GuardAuditEntryView `json:"entries"`
	Total    int                   `json:"total"`
	Requests int                   `json:"requests"`
	Blocked  int                   `json:"blocked"`
	Reviewed int                   `json:"reviewed"`
	Limit    int                   `json:"limit"`
	Offset   int                   `json:"offset"`
}

func guardAuditMatch(entry GuardAuditEntryView, result string) bool {
	switch result {
	case "", "all":
		return true
	case "blocked":
		return !entry.Allowed
	case "allowed":
		return entry.Allowed
	case "reviewed":
		return entry.Reviewed
	}
	return false
}

// GuardAudit reads host-side audit logs for known projects and tasks only, so a
// request can never address arbitrary paths through project or task IDs.
func (s *Store) GuardAudit(projectID, taskID, result string, limit, offset int) (GuardAuditState, error) {
	out := GuardAuditState{Entries: []GuardAuditEntryView{}, Limit: limit, Offset: offset}
	if result != "" && result != "all" && result != "blocked" && result != "allowed" && result != "reviewed" {
		return out, bad("结果筛选无效")
	}
	projects := map[string]string{}
	tasks := map[string]Task{}
	e := s.transaction(func(tx *sql.Tx) error {
		projectRows, e := list[Project](tx, "project")
		if e != nil {
			return e
		}
		for _, project := range projectRows {
			projects[project.ID] = project.Name
		}
		taskRows, e := list[Task](tx, "task")
		if e != nil {
			return e
		}
		for _, task := range taskRows {
			tasks[task.ID] = task
		}
		if projectID != "" {
			if _, ok := projects[projectID]; !ok {
				return &Error{404, "项目不存在"}
			}
		}
		if taskID != "" {
			task, ok := tasks[taskID]
			if !ok || (projectID != "" && task.ProjectID != projectID) {
				return &Error{404, "任务不存在"}
			}
		}
		return nil
	})
	if e != nil {
		return out, e
	}
	if taskID != "" {
		projectID = tasks[taskID].ProjectID
	}

	all := []GuardAuditEntryView{}
	for _, task := range tasks {
		if projectID != "" && task.ProjectID != projectID {
			continue
		}
		if taskID != "" && task.ID != taskID {
			continue
		}
		dir := filepath.Join(s.Root, "guard", task.ProjectID, task.ID)
		rows, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, row := range rows {
			name := row.Name()
			if row.IsDir() || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			path := filepath.Join(dir, name)
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			file, err := os.Open(path)
			if err != nil {
				continue
			}
			scan := bufio.NewScanner(file)
			scan.Buffer(make([]byte, 64<<10), 1<<20)
			for scan.Scan() {
				var entry guardAuditEntry
				if json.Unmarshal(scan.Bytes(), &entry) != nil {
					continue
				}
				view := GuardAuditEntryView{
					Time:          entry.Time,
					ProjectID:     task.ProjectID,
					ProjectName:   projects[task.ProjectID],
					TaskID:        task.ID,
					TaskName:      task.Name,
					QueueID:       strings.TrimSuffix(name, ".jsonl"),
					RunID:         entry.RunID,
					Module:        entry.Module,
					Kind:          entry.Kind,
					Command:       entry.Command,
					CWD:           entry.CWD,
					Allowed:       entry.Allowed,
					Category:      entry.Category,
					Rule:          entry.Rule,
					Reason:        entry.Reason,
					Reviewed:      entry.Reviewed,
					JudgeReason:   entry.JudgeReason,
					CommandSHA256: entry.CommandSHA256, CommandBytes: entry.CommandBytes, CommandTruncated: entry.CommandTruncated, ReviewCount: entry.ReviewCount, Scripts: entry.Scripts, CommandReview: entry.CommandReview,
				}
				out.Requests++
				if !view.Allowed {
					out.Blocked++
				}
				if view.Reviewed {
					out.Reviewed += max(1, entry.ReviewCount)
				}
				if guardAuditMatch(view, result) {
					all = append(all, view)
				}
			}
			file.Close()
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Time != all[j].Time {
			return localtime.After(all[i].Time, all[j].Time)
		}
		if all[i].TaskID != all[j].TaskID {
			return all[i].TaskID < all[j].TaskID
		}
		return all[i].QueueID < all[j].QueueID
	})
	out.Total = len(all)
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	out.Entries = append(out.Entries, all[offset:end]...)
	out.Offset = offset
	return out, nil
}

func parseGuardPage(raw string, fallback, maximum int) (int, error) {
	if raw == "" {
		return fallback, nil
	}
	value, e := strconv.Atoi(raw)
	if e != nil || value < 1 {
		return 0, bad("分页参数无效")
	}
	if value > maximum {
		value = maximum
	}
	return value, nil
}

func (s *Store) registerGuardRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/guard/audit", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		limit, e := parseGuardPage(query.Get("limit"), 100, 500)
		if e != nil {
			respond(w, 400, nil, e)
			return
		}
		offset := 0
		if raw := query.Get("offset"); raw != "" {
			offset, e = strconv.Atoi(raw)
			if e != nil || offset < 0 {
				respond(w, 400, nil, bad("分页参数无效"))
				return
			}
		}
		value, e := s.GuardAudit(query.Get("project_id"), query.Get("task_id"), query.Get("result"), limit, offset)
		respond(w, 200, value, e)
	})
}
