package platform

import (
	"database/sql"
	"encoding/json"
)

func checkAttemptProbeRefs(tx *sql.Tx, t Task, a ValidationAttempt, refs []string, status string, customProof ...bool) error {
	customComplete := len(customProof) > 0 && customProof[0]
	cited := map[string]ProbeEvent{}
	meaningfulCallback := false
	for _, ref := range refs {
		e, err := get[ProbeEvent](tx, "probe_event", ref)
		if err == errNotFound {
			continue
		}
		if err != nil {
			return err
		}
		if e.TaskID != t.ID || e.RunID != a.RunID || e.AttemptID != a.ID || !executionTimeAtOrAfter(e.CreatedAt, a.StartedAt) {
			return bad("探针证据不属于当前attempt_id")
		}
		cited[e.ID] = e
		meaningfulCallback = meaningfulCallback || e.Kind == "jsapi_callback" && (e.Status == "support_list" || e.Status == "matched" || e.Status == "observed")
	}
	if status != "reproduced" && status != "not_reproduced" {
		return nil
	}
	if len(cited) > 0 && status == "reproduced" && !meaningfulCallback && !customComplete {
		return bad("复现须引用至少一个符合判据的实际JSAPI回调；基线超时保持未知")
	}
	probes, err := list[ProbeRecord](tx, "probe_server")
	if err != nil {
		return err
	}
	for _, p := range probes {
		if p.TaskID != t.ID || p.RunID != a.RunID || p.AttemptID != a.ID {
			continue
		}
		rows, err := tx.Query("SELECT body FROM records WHERE kind='probe_event' AND json_extract(body,'$.probe_id')=?", p.ID)
		if err != nil {
			return err
		}
		pages := map[string][]ProbeEvent{}
		for rows.Next() {
			var raw []byte
			var e ProbeEvent
			if err = rows.Scan(&raw); err != nil {
				rows.Close()
				return err
			}
			if err = json.Unmarshal(raw, &e); err != nil {
				rows.Close()
				return err
			}
			if e.AttemptID == a.ID && e.RunID == a.RunID && e.TaskID == t.ID && executionTimeAtOrAfter(e.CreatedAt, a.StartedAt) {
				pages[e.PageID] = append(pages[e.PageID], e)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, c := range p.Cases {
			if c.Call == nil {
				continue
			}
			if status == "reproduced" && !c.Required {
				if customComplete {
					continue
				}
				referenced := false
				for _, e := range cited {
					referenced = referenced || e.ProbeID == p.ID && e.CaseID == c.ID
				}
				if !referenced {
					continue
				}
			}
			covered := false
			for _, events := range pages {
				completeAt := ""
				for _, e := range events {
					if e.CaseID == c.ID && e.Kind == "case_complete" {
						completeAt = e.CreatedAt
					}
				}
				if completeAt == "" {
					continue
				}
				for _, e := range events {
					if e.CaseID != c.ID || e.Bridge != c.Call.Bridge || !executionTimeAtOrAfter(completeAt, e.CreatedAt) {
						continue
					}
					if _, ok := cited[e.ID]; !ok {
						continue
					}
					if e.Kind == "jsapi_callback" {
						covered = true
					}
					// A positive variant may coexist with an inconclusive baseline. Record
					// each completed outcome; never turn that baseline into negative proof.
					if status == "reproduced" && e.Kind == "jsapi_result" {
						covered = true
					}
				}
			}
			if !covered {
				if status == "not_reproduced" {
					return bad("探针用例 " + c.ID + " 未取得完整JSAPI回调；保留阻塞或未验证结论，不能以无Sink回调判定未复现")
				}
				return bad("阳性矩阵须引用用例 " + c.ID + " 同一已完成页面的回调或明确阻塞结果")
			}
		}
	}
	if status == "not_reproduced" && len(cited) > 0 {
		hasCallback := false
		for _, e := range cited {
			hasCallback = hasCallback || e.Kind == "jsapi_callback"
		}
		if !hasCallback {
			return bad("加载、传输和桥清单不能替代JSAPI回调验证")
		}
	}
	return nil
}
