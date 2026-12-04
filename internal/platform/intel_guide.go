package platform

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"baiz/internal/localtime"
)

//go:embed intel-guide.md
var intelGuideTemplate string

const intelGuidePath = "intelligence/README.md"
const intelGuideByteBudget = 32 << 10
const intelGuideMaxItems = 120

type intelGuideReference struct {
	ID            string   `json:"id"`
	SourceTaskID  string   `json:"source_task_id"`
	SourceScope   string   `json:"source_scope"`
	Type          string   `json:"type"`
	Name          string   `json:"name,omitempty"`
	Asset         string   `json:"asset,omitempty"`
	Version       string   `json:"version,omitempty"`
	Importance    string   `json:"importance"`
	MaterialKind  string   `json:"material_kind,omitempty"`
	State         string   `json:"state,omitempty"`
	Source        string   `json:"source,omitempty"`
	UpdatedAt     string   `json:"updated_at,omitempty"`
	FetchRequired bool     `json:"fetch_required"`
	FieldsOmitted []string `json:"fields_omitted,omitempty"`
}
type intelGuideCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}
type intelGuideIndex struct {
	GeneratedAt   string                `json:"generated_at"`
	ProjectID     string                `json:"project_id"`
	TaskID        string                `json:"task_id"`
	Scope         string                `json:"scope"`
	Total         int                   `json:"total"`
	CurrentTask   int                   `json:"current_task"`
	ProjectShared int                   `json:"project_shared"`
	OtherTasks    int                   `json:"other_tasks"`
	Included      int                   `json:"included"`
	Omitted       int                   `json:"omitted"`
	Types         []intelGuideCount     `json:"types"`
	TypesOmitted  int                   `json:"types_omitted"`
	Importance    []intelGuideCount     `json:"importance"`
	MaterialKinds []intelGuideCount     `json:"material_kinds"`
	Items         []intelGuideReference `json:"items"`
}

func guideImportance(item Intelligence) string {
	if item.Details != nil && slices.Contains([]string{"high", "medium", "low", "none"}, item.Details.ValueLevel) {
		return item.Details.ValueLevel
	}
	return "unknown"
}
func guideRank(r intelGuideReference) int {
	score := slices.Index([]string{"high", "medium", "low", "unknown", "none"}, r.Importance)
	if r.SourceScope != "task" {
		score += 10
	}
	return score
}
func guideCounts(counts map[string]int) []intelGuideCount {
	out := []intelGuideCount{}
	for name, count := range counts {
		out = append(out, intelGuideCount{name, count})
	}
	slices.SortFunc(out, func(a, b intelGuideCount) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// Scope selection happens in SQL before any decryption; the guide only keeps
// bounded references, never full raw values or cross-project observations.
func (s *Store) intelligenceGuide(pid, tid, scope string) (string, error) {
	if scope == "" {
		scope = "project"
	}
	if scope != "project" && scope != "task" {
		return "", bad("scope 只接受 task/project")
	}
	index := intelGuideIndex{GeneratedAt: time.Now().In(localtime.Beijing).Format(time.RFC3339), ProjectID: pid, TaskID: tid, Scope: scope, Items: []intelGuideReference{}}
	types, importance, kinds := map[string]int{}, map[string]int{}, map[string]int{}
	e := s.transaction(func(tx *sql.Tx) error {
		task, err := get[Task](tx, "task", tid)
		if err != nil {
			return err
		}
		if task.ProjectID != pid {
			return &Error{403, "情报导览不属于当前项目/任务"}
		}
		where := "json_extract(body,'$.project_id')=?"
		args := []any{pid}
		if scope == "task" {
			where += " AND json_extract(body,'$.task_id')=?"
			args = append(args, tid)
		}
		rows, err := tx.Query("SELECT body,ciphertext FROM intelligence WHERE "+where+" ORDER BY rowid DESC", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw, sealed []byte
			if err = rows.Scan(&raw, &sealed); err != nil {
				return err
			}
			item, err := s.decodeIntel(raw, sealed)
			if err != nil {
				return err
			}
			r := intelGuideReference{ID: item.ID, SourceTaskID: item.TaskID, SourceScope: "other_task", Type: item.Type, Importance: guideImportance(item), UpdatedAt: item.UpdatedAt, FetchRequired: true, FieldsOmitted: []string{"value", "details", "research"}}
			index.Total++
			types[item.Type]++
			importance[r.Importance]++
			switch item.TaskID {
			case tid:
				r.SourceScope = "task"
				index.CurrentTask++
			case "":
				r.SourceScope = "project_shared"
				index.ProjectShared++
			default:
				index.OtherTasks++
			}
			if item.Details != nil && item.Details.AppSurface != nil {
				r.MaterialKind = item.Details.AppSurface.Kind
				r.State = item.Details.AppSurface.State
				kinds[r.MaterialKind]++
			}
			shorten := func(value, field string) string {
				runes := []rune(value)
				if len(runes) > 120 {
					r.FieldsOmitted = append(r.FieldsOmitted, field)
					return string(runes[:120]) + "…"
				}
				return value
			}
			name := item.Name
			if name == "" && item.Details != nil && item.Details.AppSurface != nil {
				surface := item.Details.AppSurface
				name = surface.Name
				if surface.Kind == "jsapi" {
					name = strings.Trim(strings.Join([]string{surface.Bridge, surface.Name}, "."), ".")
				}
				if name == "" {
					name = surface.Permission
				}
			}
			r.Name = shorten(name, "name")
			r.Asset = shorten(item.Asset, "asset")
			r.Version = shorten(item.Version, "version")
			r.Source = shorten(item.Source, "source")
			index.Items = append(index.Items, r)
			slices.SortStableFunc(index.Items, func(a, b intelGuideReference) int {
				if diff := guideRank(a) - guideRank(b); diff != 0 {
					return diff
				}
				return strings.Compare(b.UpdatedAt, a.UpdatedAt)
			})
			if len(index.Items) > intelGuideMaxItems {
				index.Items = index.Items[:intelGuideMaxItems]
			}
		}
		return rows.Err()
	})
	if e != nil {
		return "", e
	}
	index.Types = guideCounts(types)
	if len(index.Types) > 32 {
		index.TypesOmitted = len(index.Types) - 32
		index.Types = index.Types[:32]
	}
	index.Importance = guideCounts(importance)
	index.MaterialKinds = guideCounts(kinds)
	for {
		index.Included = len(index.Items)
		index.Omitted = index.Total - index.Included
		raw, err := json.MarshalIndent(index, "", "  ")
		if err != nil {
			return "", err
		}
		text := intelGuideTemplate + "\n```json\n" + string(raw) + "\n```\n"
		if len(text) <= intelGuideByteBudget {
			return text, nil
		}
		if len(index.Items) > 0 {
			index.Items = index.Items[:len(index.Items)-1]
			continue
		}
		if len(index.Types) > 0 {
			index.Types = index.Types[:len(index.Types)-1]
			index.TypesOmitted++
			continue
		}
		return "", bad("情报导览元数据超出上下文预算")
	}
}
func (rt *RuntimeIntegration) handleIntelGuide(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var input struct {
		Scope string `json:"scope"`
	}
	if !jsonBody(w, r, &input) {
		return
	}
	text, e := rt.store.intelligenceGuide(session.projectID, session.taskID, input.Scope)
	if expired := knowledgeSessionError(session); expired != nil {
		e = expired
	}
	respond(w, 200, map[string]any{"path": intelGuidePath, "guide": text, "read_only": true}, e)
}
