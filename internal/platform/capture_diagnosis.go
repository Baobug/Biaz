package platform

import "database/sql"

func captureDiagnosis(state DeviceCaptureState) string {
	if state.Cleanup != "" && state.Cleanup != "pending" {
		return ""
	}
	switch {
	case state.Status == "interrupted":
		return "设备采集已中断。核对设备是否在线、采集助手心跳是否恢复；中断期间不能算作已覆盖。"
	case state.Status == "awaiting_consent":
		return "设备正在等待 VPN 授权。请在选定测试设备上确认授权，再查看采集心跳。"
	case state.HTTPS.Decryption == "partial":
		return "只有部分 HTTPS 请求成功解密。请按目标接口核对实际报文，不能把其他接口的成功当成该接口已覆盖。"
	case state.HTTPS.Decryption == "app_rejected":
		return "已记录 TLS 握手失败。单凭握手失败不能判定证书固定；请核对设备时间、握手错误及测试服务日志。若发布包不信任测试 CA，请向研发索取信任测试 CA 的调试包，或用服务端请求日志核对。"
	case state.HTTPS.Trust == "unconfirmed" || state.HTTPS.Trust == "failed" || state.Status == "awaiting_certificate":
		return "设备的测试 CA 信任尚未通过核验。请在「HTTPS 解密准备」查看信任错误，确认测试环境配置后重新校验。"
	case state.Status == "blocked" || state.Preparation == "blocked":
		return "设备准备受阻。请先查看任务流中的失败阶段和设备错误，再核对设备连接、采集助手与授权；目前不能据此判断 App 存在保护。"
	case state.HTTPS.Mode == "opaque":
		return "当前配置仅记录 TLS 密文，不会产生 HTTPS 正文。如需明文，请使用允许测试 CA 的调试环境，或核对服务端日志。"
	case state.HTTPS.Decrypted > 0:
		return "本轮已观察到设备 HTTPS 明文。请在流量审计中核对目标接口是否确实出现。"
	case state.Status == "ready" || state.HTTPS.Decryption == "awaiting_app":
		return "尚未观察到设备 HTTPS 明文。请在目标 App 触发一个已授权的只读操作，并对照流量审计和服务端时间戳；没有报文不等于握手失败。"
	case state.Status == "preparing":
		return "正在检查设备通道；将随 VPN、证书信任和实际 HTTPS 请求更新判断。"
	}
	return ""
}

func recordCaptureDiagnosis(t *Task, previous, current DeviceCaptureState) {
	if message := captureDiagnosis(current); message != "" && message != captureDiagnosis(previous) {
		event(t, "capture_diagnosis", "抓包诊断（只读）："+message)
	}
}

func (rt *RuntimeIntegration) noteAbsentDeviceCapture(task Task) error {
	message := "本轮未建立设备采集通道。请核对设备绑定、设备环境开关和采集配置。"
	if !task.DeviceTraffic && len(taskSampleIDs(task)) == 0 {
		message = "本轮未配置 App 采集，按服务端入口测试。若要观察 App 请求，请关联目标 APK 并配置测试设备。"
	}
	return rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		event(&current, "capture_diagnosis", "抓包诊断（只读）："+message)
		return save(tx, "task", task.ID, current)
	})
}
