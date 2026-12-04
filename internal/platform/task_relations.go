package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	agentcontext "baiz/internal/agent/context"
)

func (rt *RuntimeIntegration) taskRelations(taskID string) func(context.Context) ([]agentcontext.RelationNode, error) {
	return func(ctx context.Context) ([]agentcontext.RelationNode, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out := []agentcontext.RelationNode{}
		err := rt.store.transaction(func(tx *sql.Tx) error {
			t, err := get[Task](tx, "task", taskID)
			if err != nil {
				return err
			}
			out = append(out, agentcontext.RelationNode{ID: "goal:" + t.ID, Kind: "goal", Title: t.Name, Status: t.Status, Summary: t.Goal, Pinned: true, Data: map[string]any{"goal": t.Goal, "goal_review": t.GoalReview}})
			for _, n := range t.Nodes {
				out = append(out, agentcontext.RelationNode{ID: n.ID, Kind: "task_node", Status: n.Status, Title: n.Title, Summary: n.Summary, Links: append(append([]string{}, n.DependsOn...), n.EvidenceIDs...), Group: n.Module, Active: n.Status != "completed" && n.Status != "cancelled" && n.Status != "skipped", Data: n})
			}
			if t.Validation != nil {
				for _, c := range t.Validation.Candidates {
					out = append(out, agentcontext.RelationNode{ID: "candidate:" + c.FindingID, Kind: "candidate", Title: c.Title, Status: c.Status, Summary: c.Detail, Links: append(append([]string{}, c.EvidenceIDs...), c.SourceIDs...), Group: c.Module, Active: c.Status != "reproduced" && c.Status != "not_reproduced", Data: c})
				}
			}
			for _, f := range t.Findings {
				out = append(out, agentcontext.RelationNode{ID: f.ID, Kind: "finding", Title: f.Title, Status: f.Verdict, Summary: f.Description, Links: f.EvidenceIDs, Pinned: true, Data: f})
			}
			for _, v := range t.Evidence {
				out = append(out, agentcontext.RelationNode{ID: v.ID, Kind: "evidence", Title: v.Title, Summary: v.Content, Status: "recorded", Group: v.Module, Data: v})
			}
			for _, v := range t.Commands {
				out = append(out, agentcontext.RelationNode{ID: v.ID, Kind: "command", Title: v.Command, Summary: v.Output, Status: "completed", Group: v.RunID, Data: v})
			}
			for _, f := range t.Features {
				refs := []string{}
				details := []string{}
				active := false
				for _, c := range f.Checks {
					refs = append(refs, c.EvidenceIDs...)
					details = append(details, c.Category+"："+c.Status+" "+c.Detail)
					active = active || c.Status == "blocked" || c.Status == "not_tested"
				}
				out = append(out, agentcontext.RelationNode{ID: "feature:" + f.ID, Kind: "coverage", Title: f.Name, Summary: strings.Join(details, "；"), Links: refs, Active: active, Group: f.Module, Data: f})
			}
			observations, err := tx.Query(`SELECT id,kind,CASE WHEN kind='runtime_run' THEN json_object('status',json_extract(body,'$.status'),'thread_id',json_extract(body,'$.thread_id'),'error',json_extract(body,'$.error'),'module',json_extract(body,'$.module'),'source_path','artifacts/runs/'||id||'.txt') ELSE body END FROM records WHERE kind IN ('probe_event','device_ui_action','device_ui_snapshot','agent_assignment','runtime_run') AND json_extract(body,'$.task_id')=? ORDER BY id`, taskID)
			if err != nil {
				return err
			}
			for observations.Next() {
				var id, kind string
				var raw []byte
				if err = observations.Scan(&id, &kind, &raw); err != nil {
					observations.Close()
					return err
				}
				var meta map[string]any
				if err = json.Unmarshal(raw, &meta); err != nil {
					observations.Close()
					return err
				}
				delete(meta, "output")
				summary := fmt.Sprint(meta["status"])
				if kind == "probe_event" {
					summary = fmt.Sprint(meta["kind"]) + " " + fmt.Sprint(meta["data"])
				}
				out = append(out, agentcontext.RelationNode{ID: id, Kind: kind, Title: id, Status: fmt.Sprint(meta["status"]), Summary: summary, Group: fmt.Sprint(meta["run_id"]), Active: kind == "runtime_run" && meta["status"] == "running", Data: meta})
			}
			if err = observations.Err(); err != nil {
				observations.Close()
				return err
			}
			observations.Close()
			flows, err := tx.Query("SELECT id,metadata FROM traffic WHERE task_id=? ORDER BY id", taskID)
			if err != nil {
				return err
			}
			for flows.Next() {
				var id string
				var raw []byte
				if err = flows.Scan(&id, &raw); err != nil {
					flows.Close()
					return err
				}
				var entry TrafficEntry
				if err = json.Unmarshal(raw, &entry); err != nil {
					flows.Close()
					return err
				}
				out = append(out, agentcontext.RelationNode{ID: id, Kind: "traffic", Title: entry.Method + " " + entry.URL, Status: entry.State, Summary: fmt.Sprintf("HTTP %d；%s；原始正文可用traffic_get读取", entry.Status, entry.PayloadKind), Group: entry.RunID, Data: entry})
			}
			if err = flows.Err(); err != nil {
				flows.Close()
				return err
			}
			flows.Close()
			rows, err := tx.Query(`SELECT body FROM records WHERE kind='blackboard' AND json_extract(body,'$.task_id')=? ORDER BY id`, taskID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var raw []byte
				var b BlackboardEntry
				if err = rows.Scan(&raw); err != nil {
					return err
				}
				if err = json.Unmarshal(raw, &b); err != nil {
					return err
				}
				out = append(out, agentcontext.RelationNode{ID: b.ID, Kind: "blackboard", Title: b.Title, Summary: b.Body, Status: b.Status, Links: b.EvidenceIDs, Group: b.Kind, Active: !strings.Contains(" done completed rejected excluded ", " "+b.Status+" "), Data: b})
			}
			return rows.Err()
		})
		return out, err
	}
}
