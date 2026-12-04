package platform

import (
	"baiz/internal/device"
	"database/sql"
	"net/http"
	"path/filepath"
)

// Reuse manifest/hash-backed identity enrichment. This is a display projection;
// reading the task page never starts a device, target test or model request.
func (rt *RuntimeIntegration) registerTaskSampleInfo(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/{id}/sample-info", func(w http.ResponseWriter, r *http.Request) {
		task, err := rt.store.Task(r.PathValue("id"))
		if err != nil {
			respond(w, 404, nil, err)
			return
		}
		apps := append([]TaskSampleIdentity{}, task.SampleIdentities...)
		known := map[string]bool{}
		for _, app := range apps {
			known[app.SampleID] = true
		}
		for _, sampleID := range analysisSampleIDs(task) {
			if known[sampleID] {
				continue
			}
			if r.Context().Err() != nil {
				return
			}
			var sample Sample
			err = rt.store.transaction(func(tx *sql.Tx) error { var e error; sample, e = get[Sample](tx, "sample", sampleID); return e })
			if err != nil {
				continue
			}
			fact := TaskSampleIdentity{SampleID: sample.ID, SHA256: sample.SHA256}
			path, e := rt.store.sampleFile(sample)
			if e != nil || !stagedFileMatchesContext(r.Context(), filepath.Dir(path), filepath.Base(path), sample.Size, sample.SHA256) {
				fact.Error = "样本原件不可用或哈希校验失败"
			} else if identity, e := device.ReadAPKIdentity(path); e != nil {
				fact.Error = "样本 Manifest 身份未核验"
			} else {
				fact.APKIdentity = identity
			}
			apps = append(apps, fact)
		}
		rt.enrichReportApps(r.Context(), apps)
		if r.Context().Err() != nil {
			return
		}
		reply(w, 200, map[string]any{"apps": apps})
	})
}
