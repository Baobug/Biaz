package platform

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type HTTPSState struct {
	ObservationVersion int    `json:"observation_version,omitempty"`
	PreflightReused    bool   `json:"preflight_reused,omitempty"`
	CheckedAt          string `json:"checked_at,omitempty"`
	Mode               string `json:"mode"`
	Certificate        string `json:"certificate"`
	Trust              string `json:"trust"`
	Decryption         string `json:"decryption"`
	Fingerprint        string `json:"fingerprint,omitempty"`
	ExpiresAt          string `json:"expires_at,omitempty"`
	Error              string `json:"error,omitempty"`
	TrustError         string `json:"trust_error,omitempty"`
	Cleanup            string `json:"cleanup,omitempty"`
	Failures           int    `json:"failures"`
	PreparationBlocked int    `json:"preparation_blocked,omitempty"`
	Decrypted          int    `json:"decrypted"`
}
type tlsCheckResult struct {
	Success    bool
	Detail     string
	NoResponse bool
}

func (d *runtimeDevice) prepareHTTPS() error {
	if d.capture == nil || d.capture.config.Authority == nil {
		return fmt.Errorf("当前采集会话缺少 CA")
	}
	authority := d.capture.config.Authority
	if reused, err := d.reuseTaskPreflight(authority.Fingerprint()); reused || err != nil {
		return err
	}
	d.update(func(s *DeviceCaptureState) {
		s.HTTPS = HTTPSState{Mode: "auto", Certificate: "preparing", Trust: "pending", Decryption: "pending", Fingerprint: authority.Fingerprint(), ExpiresAt: authority.Certificate.NotAfter.UTC().Format(time.RFC3339), Cleanup: "pending"}
	})
	if baseline, err := d.rt.store.deviceEnvironmentLease(d.lab.Serial); err == nil && baseline.Certificate != nil {
		if present, err := d.lab.CertificateInstalled(d.ctx, baseline.Certificate, authority.PEM()); err == nil && present {
			d.update(func(s *DeviceCaptureState) { s.HTTPS.Certificate = "device_managed"; s.HTTPS.Cleanup = "device_owned" })
			return nil
		}
	}
	lease, e := d.lab.PlanCertificate(d.ctx, authority.PEM())
	if e != nil {
		d.update(func(s *DeviceCaptureState) { s.HTTPS.Certificate = "manual_required"; s.HTTPS.Error = e.Error() })
		return nil
	}
	d.journal.Certificate = lease
	if e = d.rt.journal(d.lab.Serial, &d.journal); e != nil {
		return e
	}
	if e = d.lab.InstallCertificate(d.ctx, lease, authority.PEM()); e != nil {
		return e
	}
	if e = d.rt.journal(d.lab.Serial, &d.journal); e != nil {
		return e
	}
	d.update(func(s *DeviceCaptureState) { s.HTTPS.Certificate = "installed_system"; s.HTTPS.Error = "" })
	return nil
}
func (d *runtimeDevice) verifyHTTPS() {
	if state := d.status().HTTPS; state.PreflightReused || state.CheckedAt != "" {
		return
	}
	d.verifyHTTPSWithTimeout(12 * time.Second)
}
func (d *runtimeDevice) verifyHTTPSExplicit() {
	d.mu.Lock()
	busy := d.tlsBusy
	missing := d.probe == nil
	d.mu.Unlock()
	if busy {
		return
	}
	if missing {
		if err := d.prepareTrustProbe(); err != nil {
			d.update(func(s *DeviceCaptureState) { s.HTTPS.Error = err.Error() })
			return
		}
	}
	d.update(func(s *DeviceCaptureState) { s.HTTPS.PreflightReused = false })
	d.verifyHTTPSWithTimeout(12 * time.Second)
}
func (d *runtimeDevice) verifyHTTPSWithTimeout(wait time.Duration) {
	d.mu.Lock()
	if d.tlsBusy || d.probe == nil || d.ctx.Err() != nil {
		d.mu.Unlock()
		return
	}
	d.tlsBusy = true
	d.mu.Unlock()
	defer func() { d.mu.Lock(); d.tlsBusy = false; d.mu.Unlock(); d.releaseTrustProbe() }()
	d.update(func(s *DeviceCaptureState) {
		s.Status = "checking_tls"
		s.HTTPS.Trust = "checking"
		s.HTTPS.TrustError = ""
	})
	result := tlsCheckResult{}
	for attempt := 0; attempt < 2; attempt++ {
		result = d.checkHTTPSTrust(wait)
		if !result.NoResponse || d.ctx.Err() != nil {
			break
		}
	}
	if d.ctx.Err() != nil {
		return
	}
	if result.Success {
		d.relay.MITM.Store(true)
		d.update(func(s *DeviceCaptureState) {
			if d.vpnReady {
				s.Status = "ready"
			} else {
				s.Status = "awaiting_consent"
			}
			s.HTTPS.Trust = "verified"
			s.HTTPS.TrustError = ""
			if s.HTTPS.Certificate == "manual_required" {
				s.HTTPS.Certificate = "already_trusted"
			}
			s.HTTPS.Decryption = "awaiting_app"
			s.HTTPS.Error = ""
		})
	} else {
		d.relay.MITM.Store(false)
		d.update(func(s *DeviceCaptureState) {
			if d.vpnReady {
				s.Status = "awaiting_certificate"
			} else {
				s.Status = "awaiting_consent"
			}
			s.HTTPS.Trust = "failed"
			if result.NoResponse {
				s.HTTPS.Trust = "unconfirmed"
			}
			s.HTTPS.TrustError = "TLS 自检未通过（" + result.Detail + "）"
			s.HTTPS.Decryption = "blocked"
			if s.HTTPS.Certificate != "manual_required" {
				s.HTTPS.Error = ""
			}
			s.HTTPS.Error = strings.TrimSpace(s.HTTPS.Error + "；" + s.HTTPS.TrustError)
		})
	}
	if err := d.saveTaskPreflight(); err != nil {
		d.update(func(s *DeviceCaptureState) { s.HTTPS.Error = "无法保存任务预检结果：" + err.Error() })
	}

}

// The helper may need a moment to accept the new session. Missing control
// replies are retried once; an explicit handshake rejection is never waived.
func (d *runtimeDevice) checkHTTPSTrust(wait time.Duration) tlsCheckResult {
	d.mu.Lock()
	for len(d.tlsResults) > 0 {
		<-d.tlsResults
	}
	d.probeNonce = d.probe.NewChallenge()
	nonce := d.probeNonce
	d.mu.Unlock()
	if nonce == "" {
		return tlsCheckResult{Detail: "无法生成TLS挑战标记", NoResponse: true}
	}
	out, err := d.lab.Command(d.ctx, "shell", "am", "broadcast", "-n", "com.baiz.capture/.ControlReceiver", "-a", "com.baiz.capture.TLS_CHECK", "--es", "session", d.run.ID, "--ei", "port", fmt.Sprint(d.probe.Port), "--es", "nonce", nonce)
	if err != nil {
		return tlsCheckResult{Detail: "设备证书探测指令未送达", NoResponse: true}
	}
	if strings.Contains(string(out), "BAIZ_INVALID") || strings.Contains(string(out), "BAIZ2_INVALID") {
		return tlsCheckResult{Detail: "采集组件尚未接受当前会话", NoResponse: true}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case result := <-d.tlsResults:
		return result
	case <-d.ctx.Done():
		return tlsCheckResult{Detail: "自检会话已结束", NoResponse: true}
	case <-timer.C:
		return tlsCheckResult{Detail: "设备自检回执未响应，证书是否受信任尚未确认", NoResponse: true}
	}
}

func (rt *RuntimeIntegration) liveDevice(taskID string) *runtimeDevice {
	rt.intelMu.Lock()
	defer rt.intelMu.Unlock()
	for _, session := range rt.intelSessions {
		session.mu.Lock()
		d := session.device
		active := !session.revoked && session.taskID == taskID && session.context != nil && session.context.Err() == nil
		session.mu.Unlock()
		if active && d != nil {
			return d
		}
	}
	return nil
}
func (rt *RuntimeIntegration) registerHTTPSRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/{id}/https/ca", func(w http.ResponseWriter, r *http.Request) {
		t, e := rt.store.Task(r.PathValue("id"))
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		certificate, e := rt.taskCAPEM(t)
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.Header().Set("Content-Disposition", `attachment; filename="baiz-task-ca.pem"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Write(certificate)
	})
	mux.HandleFunc("POST /api/tasks/{id}/https/manual", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		d := rt.liveDevice(r.PathValue("id"))
		if d == nil || d.status().HTTPS.Mode != "auto" {
			respond(w, 409, nil, &Error{409, "当前没有可用的 HTTPS 准备会话"})
			return
		}
		d.mu.Lock()
		busy := d.tlsBusy
		ready := d.relay != nil && d.probe != nil
		d.mu.Unlock()
		if busy || !ready {
			respond(w, 409, nil, &Error{409, "设备仍在准备或验证，请稍后重试"})
			return
		}
		d.relay.MITM.Store(true)
		d.update(func(s *DeviceCaptureState) {
			if d.vpnReady {
				s.Status = "ready"
			} else {
				s.Status = "awaiting_consent"
			}
			s.HTTPS.Trust = "manual_declared"
			s.HTTPS.Decryption = "awaiting_app"
			s.HTTPS.Error = "手动信任配置由用户确认，仍需 App 实际 HTTPS 握手验证"
		})
		if err := d.saveTaskPreflight(); err != nil {
			respond(w, 500, nil, err)
			return
		}
		respond(w, 200, d.status(), nil)
	})
	mux.HandleFunc("POST /api/tasks/{id}/https/verify", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		d := rt.liveDevice(r.PathValue("id"))
		if d == nil || d.status().HTTPS.Mode != "auto" {
			respond(w, 409, nil, &Error{409, "本任务当前没有自动 HTTPS 准备会话；历史流量无法事后解密"})
			return
		}
		go d.verifyHTTPSExplicit()
		respond(w, 200, d.status(), nil)
	})
}

// recoverCertificateDevices also cleans trust overlays after a service restart,
// even when no new task is queued. Offline devices keep their encrypted journal.
func (rt *RuntimeIntegration) recoverCertificateDevices(ctx context.Context) {
	if rt.devices == nil {
		return
	}
	records, e := rt.store.RegisteredDevices()
	if e != nil {
		return
	}
	for _, record := range records {
		rt.recoverDeviceEnvironment(ctx, record.Serial)
	}
}
