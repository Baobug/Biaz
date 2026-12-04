package platform

import (
	"database/sql"
	"net/http"
	"strings"
)

func (s *Store) SetTaskDevice(taskID, serial string) (Task, error) {
	var task Task
	err := s.transaction(func(tx *sql.Tx) error {
		var e error
		task, e = get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		if _, _, e = contextInTx(tx, task.ProjectID, task.ID, true); e != nil {
			return e
		}
		if task.Mode != "native" {
			return bad("仅 BaizAgent 任务需要执行设备")
		}
		if task.Status == "running" || task.Status == "queued" || task.Status == "deleting" {
			return &Error{409, "请先暂停任务，等待原执行回合退出后更换设备"}
		}
		if unpackActive(task) {
			return &Error{409, "脱壳作业已在进行中，请等待完成或先取消脱壳作业"}
		}
		for _, reservation := range s.runtimeActive {
			if reservation.TaskID == task.ID {
				return &Error{409, "原设备执行回合仍在退出，请稍后更换设备"}
			}
		}
		normalizeDiscovery(&task)
		if task.Discovery.active() {
			return conflict("接口采集仍在运行，请先结束采集")
		}
		if loginInProgress(task.Login) {
			return &Error{409, "登录准备仍在运行，请先结束当前登录会话"}
		}
		if task.ReportGeneration != nil && task.ReportGeneration.Status == "running" {
			return &Error{409, "报告正在生成，请等待完成后更换设备"}
		}
		rows, e := queueRows(tx)
		if e != nil {
			return e
		}
		for _, row := range rows {
			if row.TaskID == task.ID && (row.Status == "running" || row.Status == "queued") {
				return &Error{409, "请先暂停任务并等待执行队列退出"}
			}
		}
		var active int
		if e = tx.QueryRow(`SELECT count(*) FROM records WHERE kind='runtime_run' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.status')='running'`, task.ID).Scan(&active); e != nil {
			return e
		}
		if active > 0 {
			return &Error{409, "原运行记录仍在收尾，请稍后更换设备"}
		}
		serial = strings.TrimSpace(serial)
		if e = requireDeviceTx(tx, serial); e != nil {
			return e
		}
		if serial == task.DeviceSerial {
			return nil
		}
		change := taskDeviceChange{ID: id("device_change"), TaskID: task.ID, ProjectID: task.ProjectID, PreviousSerial: task.DeviceSerial, Serial: serial, Status: task.Status, ChangedAt: now(), Login: task.Login, DeviceCapture: task.DeviceCapture}
		previous, e := get[taskHTTPSPreflight](tx, "task_https_preflight", "task_https_preflight:"+task.ID)
		if e != nil && e != errNotFound {
			return e
		}
		if e == nil {
			change.HTTPSPreflight = &previous
		}
		if e = save(tx, "task_device_change", change.ID, change); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM records WHERE kind='task_https_preflight' AND id=?", "task_https_preflight:"+task.ID); e != nil {
			return e
		}
		task.DeviceCapture = nil
		if task.Login != nil {
			task.Login = &TaskLoginPreparation{Mode: task.Login.Mode, Status: "not_requested", SessionState: "not_provided", CredentialIDs: []string{}}
		}
		oldSerial := task.DeviceSerial
		task.DeviceSerial = serial
		task.UpdatedAt = now()
		event(&task, "device_changed", "执行设备已从 "+oldSerial+" 更换为 "+serial+"；历史任务、证据与原设备恢复记录保留。新设备须重新准备登录及 HTTPS，不继承旧设备就绪状态。")
		if e = save(tx, "task", task.ID, task); e != nil {
			return e
		}
		return bumpQueue(tx)
	})
	return task, err
}
func (s *Store) registerTaskDevice(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/tasks/{id}/device", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Serial string `json:"serial"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		task, e := s.SetTaskDevice(r.PathValue("id"), body.Serial)
		respond(w, 200, task, e)
	})
}
