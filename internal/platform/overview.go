package platform

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

type DynamicValidation struct {
	Status      string   `json:"status"`
	Detail      string   `json:"detail"`
	EvidenceIDs []string `json:"evidence_ids"`
}
type OverviewFinding struct {
	Finding
	TaskID        string `json:"task_id"`
	TaskName      string `json:"task_name"`
	ProjectID     string `json:"project_id"`
	ProjectName   string `json:"project_name"`
	Mode          string `json:"mode"`
	DynamicStatus string `json:"dynamic_status"`
	CreatedAt     string `json:"created_at"`
}
type Overview struct {
	TokenUsage     TokenUsage        `json:"token_usage"`
	Tasks          map[string]int    `json:"tasks"`
	Findings       int               `json:"findings"`
	Confirmed      int               `json:"confirmed"`
	DynamicTested  int               `json:"dynamic_tested"`
	Pending        int               `json:"pending"`
	Simulated      int               `json:"simulated"`
	Knowledge      int               `json:"knowledge"`
	Severity       map[string]int    `json:"severity"`
	RecentTasks    []Task            `json:"recent_tasks"`
	RecentFindings []OverviewFinding `json:"recent_findings"`
	Activity       []Event           `json:"activity"`
}

func findingDynamicStatus(t Task, f Finding) string {
	if t.Mode == "simulation" || f.Verdict == "verified_simulation" {
		return "simulated"
	}
	v := f.DynamicValidation
	if v == nil {
		return "pending"
	}
	if v.Status == "blocked" {
		return "blocked"
	}
	if v.Detail == "" {
		return "pending"
	}
	linked := false
	for _, ref := range v.EvidenceIDs {
		for _, e := range t.Evidence {
			if e.ID == ref && e.Kind != "simulation" {
				linked = true
			}
		}
	}
	if !linked {
		return "pending"
	}
	if v.Status == "performed" || v.Status == "verified" || v.Status == "not_reproduced" {
		return v.Status
	}
	return "pending"
}
func (s *Store) Overview() (Overview, error) {
	state, e := s.State()
	usage, usageErr := s.totalTokenUsage()
	if usageErr != nil {
		return Overview{}, usageErr
	}
	out := Overview{TokenUsage: usage, Tasks: map[string]int{"total": 0, "running": 0, "queued": 0, "completed": 0, "draft": 0, "failed": 0, "paused": 0, "cancelled": 0}, Severity: map[string]int{"critical": 0, "high": 0, "medium": 0, "low": 0, "info": 0}, RecentTasks: []Task{}, RecentFindings: []OverviewFinding{}, Activity: state.Activity, Knowledge: len(state.Knowledge)}
	if e != nil {
		return out, e
	}
	names := map[string]string{}
	for _, p := range state.Projects {
		names[p.ID] = p.Name
	}
	for _, t := range state.Tasks {
		out.Tasks["total"]++
		out.Tasks[t.Status]++
		for _, f := range t.Findings {
			status := findingDynamicStatus(t, f)
			out.RecentFindings = append(out.RecentFindings, OverviewFinding{Finding: f, TaskID: t.ID, TaskName: t.Name, ProjectID: t.ProjectID, ProjectName: names[t.ProjectID], Mode: t.Mode, DynamicStatus: status, CreatedAt: t.UpdatedAt})
			if status == "simulated" {
				out.Simulated++
				continue
			}
			if f.Severity == "info" {
				continue
			}
			out.Findings++
			out.Severity[f.Severity]++
			if status == "performed" || status == "verified" || status == "not_reproduced" {
				out.DynamicTested++
			} else {
				out.Pending++
			}
			if status == "verified" && f.Verdict == "verified_dynamic" {
				out.Confirmed++
			}
		}
	}
	sort.SliceStable(state.Tasks, func(i, j int) bool { return chronologicalLess(state.Tasks[j].UpdatedAt, state.Tasks[i].UpdatedAt) })
	out.RecentTasks = state.Tasks
	if len(out.RecentTasks) > 8 {
		out.RecentTasks = out.RecentTasks[:8]
	}
	sort.SliceStable(out.RecentFindings, func(i, j int) bool {
		return chronologicalLess(out.RecentFindings[j].CreatedAt, out.RecentFindings[i].CreatedAt)
	})
	if len(out.RecentFindings) > 100 {
		out.RecentFindings = out.RecentFindings[:100]
	}
	for i := range out.Activity {
		if out.Activity[i].Kind == "native" && strings.HasPrefix(strings.TrimSpace(out.Activity[i].Message), "{") {
			var result struct {
				Summary string `json:"summary"`
			}
			if json.Unmarshal([]byte(out.Activity[i].Message), &result) == nil && result.Summary != "" {
				out.Activity[i].Message = "BaizAgent：" + result.Summary
			} else {
				out.Activity[i].Message = "BaizAgent 阶段输出已保存，可在任务执行历史中查看。"
			}
		}
	}
	if len(out.Activity) > 8 {
		out.Activity = out.Activity[:8]
	}
	return out, nil
}
func (s *Store) registerOverview(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/overview", func(w http.ResponseWriter, r *http.Request) { v, e := s.Overview(); respond(w, 200, v, e) })
}
