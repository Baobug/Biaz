package platform

type taskDeviceChange struct {
	ID             string                `json:"id"`
	TaskID         string                `json:"task_id"`
	ProjectID      string                `json:"project_id"`
	PreviousSerial string                `json:"previous_serial"`
	Serial         string                `json:"serial"`
	Status         string                `json:"status_at_change"`
	ChangedAt      string                `json:"changed_at"`
	Login          *TaskLoginPreparation `json:"previous_login,omitempty"`
	DeviceCapture  *DeviceCaptureState   `json:"previous_device_capture,omitempty"`
	HTTPSPreflight *taskHTTPSPreflight   `json:"previous_https_preflight,omitempty"`
}
