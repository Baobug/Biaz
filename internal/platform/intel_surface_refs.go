package platform

import (
	"database/sql"
	"encoding/json"
	"strings"
)

func healAppSurfaceRefsTx(tx *sql.Tx, in *IntelInput) error {
	if in.Details == nil || in.Details.AppSurface == nil {
		return nil
	}
	// Keep caller payloads and recorder originals immutable while healing references.
	raw, _ := json.Marshal(in.Details)
	var details IntelDetails
	if err := json.Unmarshal(raw, &details); err != nil {
		return err
	}
	in.Details = &details
	surface := details.AppSurface
	dropped := []string{}
	surface.EndpointIDs = filterSurfaceRefs(surface.EndpointIDs, func(ref string) bool { _, e := endpointByIDTx(tx, in.ProjectID, ref); return e == nil }, &dropped)
	surface.RelatedIntelIDs = filterSurfaceRefs(surface.RelatedIntelIDs, func(ref string) bool {
		var p string
		e := tx.QueryRow("SELECT json_extract(body,'$.project_id') FROM intelligence WHERE id=?", ref).Scan(&p)
		return e == nil && p == in.ProjectID
	}, &dropped)
	var task Task
	if in.TaskID != "" {
		var err error
		task, err = get[Task](tx, "task", in.TaskID)
		if err != nil {
			return err
		}
	}
	surface.EvidenceIDs = filterSurfaceRefs(surface.EvidenceIDs, func(ref string) bool { return in.TaskID != "" && taskGoalEvidenceTx(tx, task, ref) }, &dropped)
	if len(dropped) > 0 {
		in.Notes += "\n宿主 App 素材引用自愈：以下关联未见于本任务/项目宿主记录，已剔除并保留原观察：" + strings.Join(dropped, "、")
	}
	return nil
}
func filterSurfaceRefs(refs []string, valid func(string) bool, dropped *[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, ref := range refs {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if valid(ref) {
			out = append(out, ref)
		} else {
			*dropped = append(*dropped, ref)
		}
	}
	return out
}
func intelMetadataSearchText(values ...any) string {
	var texts []string
	var collect func(any)
	collect = func(v any) {
		switch value := v.(type) {
		case string:
			texts = append(texts, value)
		case []any:
			for _, x := range value {
				collect(x)
			}
		case map[string]any:
			for _, x := range value {
				collect(x)
			}
		}
	}
	for _, value := range values {
		raw, _ := json.Marshal(value)
		var v any
		_ = json.Unmarshal(raw, &v)
		collect(v)
	}
	return strings.Join(texts, "\n")
}
