package platform

import (
	"baiz/internal/intelmeta"
	"encoding/json"
	"reflect"
)

// A conflicting regex, permission state or API observation becomes a separate
// record; enrichment never erases an earlier observation or changes raw values.
func mergeAppSurface(a, b *intelmeta.AppSurface) (*intelmeta.AppSurface, bool, bool) {
	left, right := map[string]any{}, map[string]any{}
	raw, _ := json.Marshal(a)
	_ = json.Unmarshal(raw, &left)
	raw, _ = json.Marshal(b)
	_ = json.Unmarshal(raw, &right)
	changed, conflict := mergeSurfaceFields(left, right)
	if conflict {
		return nil, false, true
	}
	raw, _ = json.Marshal(left)
	var result intelmeta.AppSurface
	_ = json.Unmarshal(raw, &result)
	return &result, changed, false
}
func mergeSurfaceFields(a, b map[string]any) (bool, bool) {
	changed := false
	for k, v := range b {
		old, exists := a[k]
		if exists && reflect.DeepEqual(old, v) {
			continue
		}
		if !exists || ((k == "state" || k == "grant_state") && old == "unknown") {
			a[k] = v
			changed = true
			continue
		}
		if (k == "state" || k == "grant_state") && v == "unknown" {
			continue
		}
		if am, ok := old.(map[string]any); ok {
			if bm, ok := v.(map[string]any); ok {
				update, conflict := mergeSurfaceFields(am, bm)
				if conflict {
					return false, true
				}
				changed = changed || update
				continue
			}
		}
		if !reflect.DeepEqual(old, v) {
			return false, true
		}
	}
	return changed, false
}

func preserveSubmittedSurface(original IntelInput, record IntelInput) (IntelInput, error) {
	if original.Details == nil || original.Details.AppSurface == nil {
		return record, nil
	}
	if record.Details == nil {
		copy := *original.Details
		record.Details = &copy
		return record, nil
	}
	copy := *record.Details
	record.Details = &copy
	if record.Details.AppSurface == nil {
		record.Details.AppSurface = original.Details.AppSurface
		return record, nil
	}
	merged, _, conflict := mergeAppSurface(original.Details.AppSurface, record.Details.AppSurface)
	if conflict {
		return record, bad("情报记录员改写了 App 能力、权限或过滤规则原始观察")
	}
	record.Details.AppSurface = merged
	return record, nil
}
