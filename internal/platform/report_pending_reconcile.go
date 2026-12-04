package platform

import (
	"database/sql"
	"slices"
	"strings"
)

// This projection reads observations already recorded by the host. It neither
// updates the task nor changes the outcome of a validation attempt.
func reconcileReportPending(tx *sql.Tx, t Task, contributing map[string]bool) ([]reportPending, error) {
	inPlan := map[string]bool{}
	taskMaterials := map[string]bool{}
	for _, item := range t.Evidence {
		taskMaterials[item.ID] = true
	}
	sourceFindings := map[string]Finding{}
	for _, finding := range t.Findings {
		sourceFindings[finding.ID] = finding
	}
	var candidates []ValidationCandidate
	if t.Validation != nil {
		for _, c := range t.Validation.Candidates {
			inPlan[c.FindingID] = true
			inPlan[c.SourceID] = true
			for _, id := range c.SourceIDs {
				inPlan[id] = true
			}
			if !contributing[c.FindingID] && c.Status != "not_reproduced" {
				candidates = append(candidates, c)
			}
		}
	}
	// Older or interrupted tasks may already contain an observation before
	// there is a validation plan. Only include these rows with a real source.
	registered := len(candidates)
	if t.Mode != "simulation" {
		for _, f := range t.Findings {
			if f.ID == "" || inPlan[f.ID] || contributing[f.ID] || f.Disposition == "fixed" || reportVerified(t, f) ||
				f.Verdict == "verified_simulation" || f.Verdict == "not_reproduced" {
				continue
			}
			c := ValidationCandidate{FindingID: f.ID, Title: f.Title, Detail: f.Description, Status: "unverified", EvidenceIDs: slices.Clone(f.EvidenceIDs)}
			if v := f.DynamicValidation; v != nil {
				if v.Status == "not_reproduced" {
					continue
				}
				if v.Status == "blocked" {
					c.Status = "blocked"
				}
				c.EvidenceIDs = append(c.EvidenceIDs, v.EvidenceIDs...)
			}
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	attempts := make(map[string][]*ValidationAttempt)
	attemptIDs := map[string]int{}
	var ids []string
	for _, c := range candidates {
		ids = append(ids, c.EvidenceIDs...)
		if c.SourceKind == "finding" {
			ids = append(ids, sourceFindings[c.SourceID].EvidenceIDs...)
		}
	}
	for i := range t.ValidationAttempts {
		a := &t.ValidationAttempts[i]
		attempts[a.FindingID] = append(attempts[a.FindingID], a)
		attemptIDs[a.ID]++
		ids = append(ids, a.EvidenceIDs...)
	}
	observed, err := reportPendingObservations(tx, t, ids)
	if err != nil {
		return nil, err
	}

	var pending []reportPending
	for i, c := range candidates {
		row := reportPending{ID: c.FindingID, Title: c.Title, Status: c.Status, Detail: c.Detail}
		notes := []string{}
		a, note := pendingAttempt(c, attempts[c.FindingID], attemptIDs)
		if note != "" {
			notes = append(notes, note)
		}
		original := c.EvidenceIDs
		refs := slices.Clone(original)
		// A finding can enter the validation plan with an empty reference
		// list even though the source already cites an original observation.
		var sourceRefs []string
		if c.SourceKind == "finding" && c.SourceID != "" && c.AttemptID == "" && a == nil {
			sourceRefs = sourceFindings[c.SourceID].EvidenceIDs
			refs = append(refs, sourceRefs...)
		}
		if a != nil {
			refs = append(refs, a.EvidenceIDs...)
		}
		seen := map[string]bool{}
		var missing, materials, restored, fromSource []string
		for _, ref := range refs {
			if ref == "" || seen[ref] {
				continue
			}
			seen[ref] = true
			if !observed[ref].belongsTo(c, a) {
				if taskMaterials[ref] {
					materials = append(materials, ref)
				} else {
					missing = append(missing, ref)
				}
				continue
			}
			row.EvidenceIDs = append(row.EvidenceIDs, ref)
			if !slices.Contains(original, ref) {
				if slices.Contains(sourceRefs, ref) {
					fromSource = append(fromSource, ref)
				} else {
					restored = append(restored, ref)
				}
			}
		}
		if i >= registered {
			if len(row.EvidenceIDs) == 0 {
				continue
			}
			notes = append(notes, "宿主发现记录已有原始观察，缺少对应的候选结论。")
		}
		if len(restored) != 0 {
			notes = append(notes, "已从宿主尝试 "+a.ID+"（运行 "+a.RunID+"）补录引用 "+strings.Join(restored, "、")+"。")
		}
		if len(fromSource) != 0 {
			notes = append(notes, "已从原发现 "+c.SourceID+" 补录观察引用 "+strings.Join(fromSource, "、")+"。")
		}
		if len(materials) != 0 {
			notes = append(notes, "已登记任务材料，尚缺原始观察关联："+strings.Join(materials, "、")+"。")
		}
		if len(missing) != 0 {
			notes = append(notes, "以下原始引用缺失或归属无法核对："+strings.Join(missing, "、")+"。")
		}
		if len(row.EvidenceIDs) == 0 && len(notes) == 0 {
			notes = append(notes, "尚无可核对的原始观察引用。")
		}
		if len(notes) > 0 {
			if row.Detail != "" {
				row.Detail += "\n"
			}
			row.Detail += strings.Join(notes, "\n")
		}
		pending = append(pending, row)
	}
	return pending, nil
}

func pendingAttempt(c ValidationCandidate, attempts []*ValidationAttempt, idCount map[string]int) (*ValidationAttempt, string) {
	var selected *ValidationAttempt
	if c.AttemptID != "" {
		for _, a := range attempts {
			if a.ID == c.AttemptID {
				selected = a
				break
			}
		}
		if selected == nil {
			return nil, "找不到属于本候选的宿主尝试 " + c.AttemptID + "。"
		}
	} else if validationTerminal(c.Status) && len(attempts) > 0 {
		if len(attempts) != 1 {
			return nil, "历史中有多个尝试，缺少本条结论的尝试编号。"
		}
		selected = attempts[0]
	}
	if selected != nil && (selected.ID == "" || idCount[selected.ID] != 1 || selected.RunID == "" || selected.Status != c.Status || selected.StartedAt == "") {
		return nil, "宿主尝试的身份、时间或状态无法与本条结论核对。"
	}
	return selected, ""
}

type reportObservationOwner struct {
	run, attempt, at string
}

func (o reportObservationOwner) belongsTo(c ValidationCandidate, a *ValidationAttempt) bool {
	if o.run == "" {
		return false
	}
	if a == nil {
		return o.attempt == "" && c.AttemptID == ""
	}
	return o.run == a.RunID && (o.attempt == "" || o.attempt == a.ID) &&
		executionTimeAtOrAfter(o.at, a.StartedAt) &&
		(a.CompletedAt == "" || executionTimeAtOrAfter(a.CompletedAt, o.at))
}

func reportPendingObservations(tx *sql.Tx, t Task, ids []string) (map[string]reportObservationOwner, error) {
	out := make(map[string]reportObservationOwner)
	if len(ids) == 0 {
		return out, nil
	}
	add := func(id string, owner reportObservationOwner) {
		if _, duplicate := out[id]; duplicate {
			owner = reportObservationOwner{}
		}
		out[id] = owner
	}
	for _, cmd := range t.Commands {
		if cmd.ExitCode != nil {
			add(cmd.ID, reportObservationOwner{run: cmd.RunID, at: cmd.CreatedAt})
		}
	}
	rows, err := tx.Query(`WITH refs(id) AS (SELECT DISTINCT value FROM json_each(?))
		SELECT id, run_id, '', started_at FROM traffic WHERE id IN (SELECT id FROM refs) AND task_id=? AND project_id=?
		UNION ALL
		SELECT id, json_extract(body,'$.run_id'), coalesce(json_extract(body,'$.attempt_id'),''), coalesce(json_extract(body,'$.created_at'),'')
		FROM records WHERE id IN (SELECT id FROM refs) AND kind IN ('probe_event','device_ui_action','device_ui_snapshot')
		AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.project_id')=? AND json_extract(body,'$.run_id') IS NOT NULL`,
		marshalIDs(ids), t.ID, t.ProjectID, t.ID, t.ProjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var owner reportObservationOwner
		if err := rows.Scan(&id, &owner.run, &owner.attempt, &owner.at); err != nil {
			return nil, err
		}
		add(id, owner)
	}
	return out, rows.Err()
}
