package platform

import (
	"database/sql"
	"encoding/json"
)

func goalInteractionPackage(t Task, pkg string) bool {
	if pkg == "" {
		return true
	} // Legacy actions did not persist a target package.
	if uiSystemTargets[pkg] {
		return false
	}
	if uiBrowserPackages[pkg] {
		return true
	}
	if t.DeviceCapture != nil && t.DeviceCapture.Package != "" {
		return pkg == t.DeviceCapture.Package
	}
	for _, sample := range t.SampleIdentities {
		if sample.Package != "" && sample.Package == pkg {
			return true
		}
	}
	if t.Login != nil && t.Login.Package != "" {
		return pkg == t.Login.Package
	}
	return false
}

func goalDeliveryObservedTx(tx *sql.Tx, t Task, action uiAction) (bool, error) {
	if action.TargetPackage != "" && !uiBrowserPackages[action.TargetPackage] || action.ProbeID == "" || action.RunID == "" {
		return false, nil
	}
	probe, err := get[ProbeRecord](tx, "probe_server", action.ProbeID)
	if err == errNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if probe.TaskID != t.ID || probe.ProjectID != t.ProjectID || probe.RunID != action.RunID || !probeOpenURL(probe, action.URL) {
		return false, nil
	}
	caseID := ""
	for _, c := range probe.Cases {
		if c.URL == action.URL {
			caseID = c.ID
			break
		}
	}
	rows, err := tx.Query(`SELECT body FROM records WHERE kind='probe_event' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.project_id')=? AND json_extract(body,'$.run_id')=? AND json_extract(body,'$.probe_id')=? AND json_extract(body,'$.kind') IN ('page_loaded','page_request') AND json_extract(body,'$.proof')='server_observed'`, t.ID, t.ProjectID, action.RunID, probe.ID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return false, err
		}
		var event ProbeEvent
		if err = json.Unmarshal(raw, &event); err != nil {
			return false, err
		}
		if !executionTimeAtOrAfter(event.CreatedAt, action.CreatedAt) {
			continue
		}
		// Raw custom-page requests may omit case_id. A single-case/legacy
		// probe remains attributable; ambiguous requests cannot prove another case.
		if event.CaseID == caseID || event.Kind == "page_request" && event.CaseID == "" && len(probe.Cases) <= 1 {
			return true, nil
		}
	}
	return false, rows.Err()
}
