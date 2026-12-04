package platform

import (
	"database/sql"
	"net/http"
	"slices"
)

// Agent-facing endpoint registry tools: endpoint_record anchors discovered
// endpoints (from decompile, GUI observation or manual analysis) into the
// project asset catalog; endpoint_list reads it back with coverage truth.
// Traffic-derived endpoints bypass these handlers (saveTraffic upserts directly).

func (rt *RuntimeIntegration) registerEndpointAgentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/internal/endpoint/record", rt.handleEndpointRecord)
	mux.HandleFunc("POST /api/internal/endpoint/list", rt.handleEndpointList)
}

func (rt *RuntimeIntegration) handleEndpointRecord(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		Endpoints []EndpointInput `json:"endpoints"`
		FindingID string          `json:"finding_id"`
		FeatureID string          `json:"feature_id"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if len(body.Endpoints) == 0 || len(body.Endpoints) > 50 {
		respond(w, 400, nil, bad("endpoints 必须为 1-50 条"))
		return
	}
	if len(body.FindingID) > 100 || len(body.FeatureID) > 100 {
		respond(w, 400, nil, bad("锚点标识过长"))
		return
	}
	var recorded []EndpointRecord
	e := rt.store.transaction(func(tx *sql.Tx) error {
		t, e := get[Task](tx, "task", session.taskID)
		if e != nil {
			return e
		}
		q, e := get[QueueEntry](tx, moduleQueueKind, session.queueID)
		if e != nil {
			return e
		}
		if q.Status != "running" || t.ProjectID != session.projectID {
			return &Error{409, "运行已结束"}
		}
		if body.FindingID != "" && !slices.ContainsFunc(t.Findings, func(f Finding) bool { return f.ID == body.FindingID }) {
			return bad("finding_id 不属于当前任务")
		}
		if body.FeatureID != "" && !slices.ContainsFunc(t.Features, func(f FeatureCoverage) bool { return f.ID == body.FeatureID }) {
			return bad("feature_id 不属于当前任务")
		}
		scope := mustProjectScope(tx, t.ProjectID)
		recorded = recorded[:0]
		for _, in := range body.Endpoints {
			if in.Source == "traffic" {
				return bad("traffic 来源仅由宿主真实流量登记")
			}
			norm, e := scopedEndpoint(in, scope)
			if e != nil {
				return e
			}
			for _, ref := range norm.EvidenceIDs {
				if !taskGoalEvidenceTx(tx, t, ref) {
					return bad("端点证据不属于本任务真实宿主记录：" + ref)
				}
			}
			rec, e := upsertEndpointTx(tx, t.ProjectID, norm, t.ID, body.FindingID, body.FeatureID, "")
			if e != nil {
				return e
			}
			recorded = append(recorded, rec)
		}
		return nil
	})
	if e != nil {
		respond(w, 200, nil, e)
		return
	}
	respond(w, 200, map[string]any{"recorded": len(recorded), "endpoints": recorded}, nil)
}

func (rt *RuntimeIntegration) handleEndpointList(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		Q      string `json:"q"`
		Host   string `json:"host"`
		Tested string `json:"tested"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
		Scope  string `json:"scope"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if body.Limit < 1 || body.Limit > 500 {
		body.Limit = 200
	}
	if body.Tested != "" && body.Tested != "true" && body.Tested != "false" {
		respond(w, 400, nil, bad("tested 只接受 true/false"))
		return
	}
	if len(body.Q) > 200 || len(body.Host) > 500 {
		respond(w, 400, nil, bad("筛选参数过长"))
		return
	}
	if body.Offset < 0 || (body.Scope != "" && body.Scope != "task" && body.Scope != "project") {
		respond(w, 400, nil, bad("scope/offset 无效"))
		return
	}
	if body.Scope == "" {
		body.Scope = "project"
	}
	taskID := ""
	if body.Scope == "task" {
		taskID = session.taskID
	}
	var catalog EndpointCatalog
	e := rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		catalog, err = endpointQueryTx(tx, session.projectID, taskID, body.Q, body.Host, body.Tested, body.Limit, body.Offset)
		return err
	})
	if e != nil {
		respond(w, 200, nil, e)
		return
	}
	respond(w, 200, map[string]any{"items": catalog.Items, "summary": catalog.Summary, "matched": catalog.Matched, "limit": catalog.Limit, "offset": catalog.Offset, "next_offset": catalog.NextOffset, "scope": body.Scope, "required_next": "按 next_offset 分页直到 null；scope=task 核对本任务，project 仅供历史参考。已执行检查不代表安全或漏洞成立；未测端点逐项补测或说明限制。"}, nil)
}
