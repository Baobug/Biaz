package platform

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"

	"baiz/internal/device"
)

type deepLinkCatalog struct {
	SampleID string `json:"sample_id"`
	Path     string `json:"path,omitempty"`
	Total    int    `json:"total"`
	Error    string `json:"error,omitempty"`
}

func indexPreparedDeepLinks(workspace string, sample Sample) deepLinkCatalog {
	result := deepLinkCatalog{SampleID: sample.ID}
	if len(sample.SHA256) != 64 {
		result.Error = "样本哈希无效"
		return result
	}
	if _, err := hex.DecodeString(sample.SHA256); err != nil {
		result.Error = "样本哈希无效"
		return result
	}
	routes, err := device.APKDeepLinks(filepath.Join(workspace, sample.ID+".blob"))
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Path = filepath.Join("artifacts", "routes", sample.SHA256+".json")
	result.Total = len(routes)
	raw, _ := json.MarshalIndent(routes, "", "  ")
	if err = workspaceWrite(workspace, result.Path, raw); err != nil {
		result.Error = err.Error()
		result.Path = ""
	}
	return result
}

func (rt *RuntimeIntegration) handleDeepLinks(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		SampleID string `json:"sample_id"`
		Offset   int    `json:"offset"`
		Limit    int    `json:"limit"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if body.Offset < 0 || body.Limit < 0 || body.Limit > 100 {
		respond(w, 400, nil, bad("分页须为 offset>=0，limit 为1–100"))
		return
	}
	if body.Limit == 0 {
		body.Limit = 50
	}
	task, err := rt.store.Task(session.taskID)
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	if !slices.Contains(analysisSampleIDs(task), body.SampleID) {
		respond(w, 403, nil, bad("样本不属于当前任务"))
		return
	}
	var sample Sample
	err = rt.store.transaction(func(tx *sql.Tx) error { var e error; sample, e = get[Sample](tx, "sample", body.SampleID); return e })
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	path, err := rt.store.sampleFile(sample)
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	routes, err := device.APKDeepLinks(path)
	if err != nil {
		respond(w, 400, nil, err)
		return
	}
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	index := filepath.Join("artifacts", "routes", sample.SHA256+".json")
	raw, _ := json.MarshalIndent(routes, "", "  ")
	if err = workspaceWrite(root, index, raw); err != nil {
		respond(w, 200, nil, err)
		return
	}
	start := min(body.Offset, len(routes))
	end := min(start+body.Limit, len(routes))
	var next *int
	if end < len(routes) {
		v := end
		next = &v
	}
	respond(w, 200, map[string]any{"sample_id": sample.ID, "sha256": sample.SHA256, "total": len(routes), "offset": start, "next_offset": next, "routes": routes[start:end], "index_path": index, "note": "完整 Manifest intent-filter 清单，按 next_offset 取全；scheme/host 跨 data 标签按 Android 合并语义组合，path_constraints 是实际约束。外部探针限 exported/enabled=true 且 VIEW+BROWSABLE，其他项说明不可投递或条件未知。不能把 Manifest 清单当成已验证可达；继续追实际路由、参数和编码并逐项留证。"}, nil)
}
