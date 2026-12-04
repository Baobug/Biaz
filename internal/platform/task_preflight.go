package platform

import (
	"baiz/internal/device"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"baiz/internal/localtime"
)

type taskHTTPSPreflight struct {
	TaskID         string     `json:"task_id"`
	Serial         string     `json:"serial"`
	Fingerprint    string     `json:"fingerprint"`
	RunID          string     `json:"run_id"`
	CheckedAt      string     `json:"checked_at"`
	CertificateRef string     `json:"certificate_ref,omitempty"`
	State          HTTPSState `json:"state"`
}

func (s *Store) taskPreflight(taskID, serial, fingerprint string) (*taskHTTPSPreflight, error) {
	var v taskHTTPSPreflight
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		v, err = get[taskHTTPSPreflight](tx, "task_https_preflight", "task_https_preflight:"+taskID)
		return err
	})
	if err == errNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v.Serial != serial || v.Fingerprint != fingerprint {
		return nil, nil
	}
	return &v, nil
}
func (d *runtimeDevice) reuseTaskPreflight(fingerprint string) (bool, error) {
	cached, err := d.rt.store.taskPreflight(d.t.ID, d.lab.Serial, fingerprint)
	if err != nil || cached == nil {
		return false, err
	}
	// A failed or unconfirmed probe is not a stable device property: replaying
	// it would make one transient handshake failure permanent for the task.
	// Re-plan and probe again instead of reusing the cached verdict.
	if cached.State.Trust != "verified" && cached.State.Trust != "manual_declared" {
		return false, nil
	}
	// Manually configured trust can disappear outside Baiz (for example after a
	// reboot of a hand-configured device), so confirm it again rather than
	// reporting a trust state that no longer exists.
	if cached.State.Trust == "verified" && cached.State.Certificate == "manual_required" {
		return false, nil
	}
	if cached.CertificateRef != "" {
		var raw string
		err = d.rt.store.transaction(func(tx *sql.Tx) error {
			var e error
			raw, e = d.rt.store.runtimeSecret(tx, cached.CertificateRef)
			return e
		})
		if err != nil {
			return false, err
		}
		var lease device.CertificateLease
		if err = json.Unmarshal([]byte(raw), &lease); err != nil {
			return false, err
		}
		d.journal.Certificate = &lease
		if err = d.rt.journal(d.lab.Serial, &d.journal); err != nil {
			return false, err
		}
		if err = d.lab.InstallCertificate(d.ctx, &lease, d.capture.config.Authority.PEM()); err != nil {
			return false, err
		}
		// Installing may mount under a new mount ID (for example after a
		// reboot); persist it so cleanup verifies the mount it actually owns.
		d.journal.Certificate = &lease
		if err = d.rt.journal(d.lab.Serial, &d.journal); err != nil {
			return false, err
		}
	}
	state := cached.State
	state.PreflightReused = true
	state.CheckedAt = cached.CheckedAt
	state.Decrypted = 0
	state.Failures = 0
	state.PreparationBlocked = 0
	state.Decryption = "awaiting_app"
	if state.Trust != "verified" && state.Trust != "manual_declared" {
		state.Decryption = "blocked"
	}
	d.update(func(s *DeviceCaptureState) { s.HTTPS = state })
	d.relay.MITM.Store(state.Trust == "verified" || state.Trust == "manual_declared")
	return true, nil
}
func (d *runtimeDevice) saveTaskPreflight() error {
	state := d.status().HTTPS
	checked := localtime.Stamp()
	state.CheckedAt = checked
	d.update(func(s *DeviceCaptureState) { s.HTTPS.CheckedAt = checked })
	v := taskHTTPSPreflight{TaskID: d.t.ID, Serial: d.lab.Serial, Fingerprint: state.Fingerprint, RunID: d.run.ID, CheckedAt: checked, State: state}
	return d.rt.store.transaction(func(tx *sql.Tx) error {
		if d.journal.Certificate != nil {
			raw, err := json.Marshal(d.journal.Certificate)
			if err != nil {
				return err
			}
			ref, err := d.rt.store.putRuntimeSecret(tx, string(raw))
			if err != nil {
				return err
			}
			v.CertificateRef = ref
		}
		return save(tx, "task_https_preflight", "task_https_preflight:"+v.TaskID, v)
	})
}
func (d *runtimeDevice) prepareTrustProbe() error {
	probe, err := d.relay.StartTrustProbe()
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.probe = probe
	d.mu.Unlock()
	port := fmt.Sprint(probe.Port)
	d.journal.ProbeRemote = "tcp:" + port
	d.journal.ProbeLocal = "tcp:" + port
	if err = d.rt.journal(d.lab.Serial, &d.journal); err != nil {
		probe.Close()
		return err
	}
	if _, err = d.lab.Command(d.ctx, "reverse", "--no-rebind", d.journal.ProbeRemote, d.journal.ProbeLocal); err != nil {
		probe.Close()
		return fmt.Errorf("证书探测端口映射失败: %w", err)
	}
	d.journal.ProbeEstablished = true
	return nil
}

// The trust-check listener and its owned reverse mapping are temporary, not part of the device CA baseline.
func (d *runtimeDevice) releaseTrustProbe() {
	if d.prepared == nil {
		return
	}
	<-d.prepared
	d.uiMu.Lock()
	defer d.uiMu.Unlock()
	d.mu.Lock()
	probe := d.probe
	if d.tlsBusy || probe == nil {
		d.mu.Unlock()
		return
	}
	d.probe = nil
	d.mu.Unlock()
	probe.Close()
	if !d.journal.ProbeEstablished || d.lab == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := d.lab.Command(ctx, "reverse", "--list")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[len(fields)-2] == d.journal.ProbeRemote && fields[len(fields)-1] == d.journal.ProbeLocal {
			if _, err = d.lab.Command(ctx, "reverse", "--remove", d.journal.ProbeRemote); err != nil {
				return
			}
			break
		}
	}
	d.journal.ProbeEstablished = false
	d.journal.ProbeRemote = ""
	d.journal.ProbeLocal = ""
	_ = d.rt.journal(d.lab.Serial, &d.journal)
}
