package platform

import (
	"strings"
	"testing"
)

func TestCaptureDiagnosisFollowsActualHTTPSObservations(t *testing.T) {
	var task Task
	states := []DeviceCaptureState{{Status: "preparing"}, {Status: "awaiting_consent"}, {Status: "awaiting_certificate"}, {Status: "ready", HTTPS: HTTPSState{Trust: "verified", Decryption: "awaiting_app"}}, {Status: "ready", HTTPS: HTTPSState{Trust: "verified", Decryption: "app_rejected", Failures: 1}}, {Status: "ready", HTTPS: HTTPSState{Trust: "verified", Decryption: "app_rejected", Failures: 2}}, {Status: "ready", HTTPS: HTTPSState{Decryption: "partial", Decrypted: 1, Failures: 2}}, {Status: "stopped", Cleanup: "restored"}}
	var previous DeviceCaptureState
	for _, current := range states {
		recordCaptureDiagnosis(&task, previous, current)
		previous = current
	}
	want := []string{"正在检查", "VPN 授权", "信任尚未通过", "尚未观察到", "不能判定证书固定", "部分 HTTPS"}
	if len(task.Events) != len(want) {
		t.Fatal(task.Events)
	}
	for index, fragment := range want {
		if !strings.Contains(task.Events[index].Message, fragment) {
			t.Fatalf("event %d: %s", index, task.Events[index].Message)
		}
	}
}
