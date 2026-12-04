package platform

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"baiz/internal/companion"
	"baiz/internal/device"
)

type DeviceEnvironmentConfig struct {
	Enabled   bool   `json:"enabled"`
	HTTPSMode string `json:"https_mode"`
	AutoRoot  bool   `json:"auto_root"`
}
type DeviceEnvironment struct {
	RecoveryPending        bool                    `json:"recovery_pending,omitempty"`
	CompanionAttemptSHA256 string                  `json:"companion_attempt_sha256,omitempty"`
	CompanionSHA256        string                  `json:"companion_sha256,omitempty"`
	Serial                 string                  `json:"serial"`
	Config                 DeviceEnvironmentConfig `json:"config"`
	Status                 string                  `json:"status"`
	Certificate            string                  `json:"certificate"`
	Fingerprint            string                  `json:"fingerprint,omitempty"`
	ExpiresAt              string                  `json:"expires_at,omitempty"`
	Capture                string                  `json:"capture"`
	VPN                    string                  `json:"vpn"`
	UI                     string                  `json:"ui"`
	Proxy                  string                  `json:"proxy"`
	Root                   string                  `json:"root"`
	Error                  string                  `json:"error,omitempty"`
	UpdatedAt              string                  `json:"updated_at"`
}
type deviceEnvironmentLease struct {
	Serial       string
	Certificate  *device.CertificateLease
	VPN          *device.VPNPermissionLease
	RootOriginal string
}
type deviceEnvironmentJob struct {
	cancel context.CancelFunc
	done   chan struct{}
}

var deviceSerialSyntax = regexp.MustCompile(`^[A-Za-z0-9\[][A-Za-z0-9._:\[\]-]{0,127}$`)

func validDeviceSerial(serial string) bool { return deviceSerialSyntax.MatchString(serial) }
func defaultDeviceEnvironment(serial string) DeviceEnvironment {
	return DeviceEnvironment{Serial: serial, Config: DeviceEnvironmentConfig{Enabled: true, HTTPSMode: "auto", AutoRoot: true}, Status: "not_prepared", Certificate: "pending", Capture: "pending", VPN: "pending", UI: "pending", Proxy: "managed_vpn", Root: "unknown"}
}
func (s *Store) deviceEnvironment(serial string) (DeviceEnvironment, error) {
	v := defaultDeviceEnvironment(serial)
	err := s.transaction(func(tx *sql.Tx) error {
		saved, e := get[DeviceEnvironment](tx, "device_environment", "environment:"+serial)
		if e == errNotFound {
			return nil
		}
		if e != nil {
			return e
		}
		v = saved
		return nil
	})
	return v, err
}
func (s *Store) saveDeviceEnvironment(v DeviceEnvironment) error {
	v.UpdatedAt = now()
	return s.transaction(func(tx *sql.Tx) error {
		if _, e := get[map[string]any](tx, "device", "android:"+v.Serial); e == errNotFound {
			previous, err := get[DeviceEnvironment](tx, "device_environment", "environment:"+v.Serial)
			if err != nil && err != errNotFound {
				return err
			}
			if err == nil && previous.Status == "unregistered" {
				v.Config.Enabled = false
				v.Status = "unregistered"
				v.RecoveryPending = v.RecoveryPending || previous.RecoveryPending
			}
		} else if e != nil {
			return e
		}

		return save(tx, "device_environment", "environment:"+v.Serial, v)
	})
}
func (s *Store) deviceEnvironmentLease(serial string) (deviceEnvironmentLease, error) {
	v := deviceEnvironmentLease{Serial: serial}
	err := s.transaction(func(tx *sql.Tx) error {
		key := "environment_lease:" + serial
		record, e := get[sealedDeviceJournal](tx, "device_environment_lease", key)
		if e == errNotFound {
			return nil
		}
		if e != nil {
			return e
		}
		n := s.aead.NonceSize()
		if len(record.Data) < n {
			return bad("设备环境恢复记录损坏")
		}
		raw, e := s.aead.Open(nil, record.Data[:n], record.Data[n:], []byte(key))
		if e != nil {
			return e
		}
		return json.Unmarshal(raw, &v)
	})
	return v, err
}
func (s *Store) saveDeviceEnvironmentLease(v deviceEnvironmentLease) error {
	key := "environment_lease:" + v.Serial
	raw, e := json.Marshal(v)
	if e != nil {
		return e
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, e = rand.Read(nonce); e != nil {
		return e
	}
	data := s.aead.Seal(nonce, nonce, raw, []byte(key))
	return s.transaction(func(tx *sql.Tx) error {
		return save(tx, "device_environment_lease", key, sealedDeviceJournal{Data: data})
	})
}
func (rt *RuntimeIntegration) requestDeviceEnvironment(serial string, restore bool) (DeviceEnvironment, error) {
	if rt.devices == nil || !validDeviceSerial(serial) {
		return DeviceEnvironment{}, bad("设备服务或序列号无效")
	}
	registered, err := rt.store.deviceRegistered(serial)
	if err != nil {
		return DeviceEnvironment{}, err
	}
	if !registered {
		return DeviceEnvironment{}, errNotFound
	}
	rt.environmentMu.Lock()
	defer rt.environmentMu.Unlock()
	if rt.environments == nil {
		rt.environments = map[string]*deviceEnvironmentJob{}
	}
	state, err := rt.store.deviceEnvironment(serial)
	if err != nil {
		return state, err
	}
	if rt.environments[serial] != nil {
		return state, nil
	}
	rt.mu.Lock()
	closed := rt.closed
	rt.mu.Unlock()
	if closed {
		return state, bad("宿主正在关闭")
	}
	if !restore && !state.Config.Enabled {
		return state, nil
	}
	var busy int
	if err = rt.store.transaction(func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM records WHERE kind='task' AND json_extract(body,'$.device_serial')=? AND json_extract(body,'$.status') IN ('running','queued')`, serial).Scan(&busy)
	}); err != nil {
		return state, err
	}
	if busy > 0 {
		state.Status = "waiting_idle"
		state.Error = "设备正被任务使用，基础环境将在空闲时准备或恢复"
		if restore {
			state.Config.Enabled = false
		}
		return state, rt.store.saveDeviceEnvironment(state)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	job := &deviceEnvironmentJob{cancel: cancel, done: make(chan struct{})}
	rt.environments[serial] = job
	state.Status = "preparing"
	if restore {
		state.Status = "restoring"
	}
	state.Error = ""
	if err = rt.store.saveDeviceEnvironment(state); err != nil {
		cancel()
		delete(rt.environments, serial)
		return state, err
	}
	go func(state DeviceEnvironment) {
		defer close(job.done)
		defer cancel()
		defer func() { rt.environmentMu.Lock(); delete(rt.environments, serial); rt.environmentMu.Unlock() }()
		lab, e := rt.devices.manager.AcquireLab(ctx, serial)
		if e == nil {
			defer lab.Close()
			if restore {
				e = rt.restoreDeviceEnvironmentWithLab(ctx, lab, &state)
			} else {
				e = rt.prepareDeviceEnvironment(ctx, lab, &state)
			}
		}
		if e != nil {
			state.Status = "needs_attention"
			if lab == nil {
				state.Status = "offline"
			}
			state.Error = truncateText(e.Error(), 1000)
			if ctx.Err() != nil {
				state.Status = "interrupted"
			}
		} else if restore {
			state.Status = "disabled"
			state.Config.Enabled = false
		} else {
			state.Status = "ready"
		}
		_ = rt.store.saveDeviceEnvironment(state)
		if state.Status == "ready" {
			_ = rt.wakeDeviceEnvironmentTasks(serial)
		}
	}(state)
	return state, nil
}
func (rt *RuntimeIntegration) ensureDeviceCompanion(ctx context.Context, lab *device.Lab) (companion.Artifact, error) {
	artifact, err := companion.Resolve(rt.store.Root)
	if err == nil {
		err = lab.EnsureCompanion(ctx, artifact.Path, artifact.SHA256)
	}
	return artifact, err
}
func (rt *RuntimeIntegration) prepareDeviceEnvironment(ctx context.Context, lab *device.Lab, state *DeviceEnvironment) error {
	artifact, err := companion.Resolve(rt.store.Root)
	state.CompanionAttemptSHA256 = artifact.SHA256
	if err != nil {
		return err
	}
	// Finish any interrupted task lease before touching the device baseline.
	if e := rt.restoreWithLab(ctx, lab); e != nil {
		return e
	}
	lease, err := rt.store.deviceEnvironmentLease(lab.Serial)
	if err != nil {
		return err
	}
	uid, err := lab.Command(ctx, "shell", "id", "-u")
	if err != nil {
		return err
	}
	state.Root = strings.TrimSpace(string(uid))
	if state.Root == "2000" && lab.Emulator && state.Config.AutoRoot {
		if lease.RootOriginal == "" {
			lease.RootOriginal = "shell"
			if err = rt.store.saveDeviceEnvironmentLease(lease); err != nil {
				return err
			}
		}
		if err = lab.SetRoot(ctx, false); err != nil {
			return err
		}
		state.Root = "root"
	} else if state.Root == "0" {
		state.Root = "root"
	}
	err = lab.EnsureCompanion(ctx, artifact.Path, artifact.SHA256)
	if err != nil {
		return err
	}
	state.Capture, state.UI = "installed", "installed"
	state.CompanionSHA256 = artifact.SHA256
	if lab.Emulator {
		if lease.VPN == nil {
			permission, e := lab.PlanVPNPermission(ctx)
			if e != nil {
				return e
			}
			lease.VPN = permission
			if e = rt.store.saveDeviceEnvironmentLease(lease); e != nil {
				return e
			}
		}
		if lease.VPN != nil {
			if e := lab.ApplyVPNPermission(ctx, lease.VPN); e != nil {
				return e
			}
		}
		state.VPN = "authorized"
	} else {
		state.VPN = "manual_consent"
	}
	state.Proxy = "managed_vpn_idle" // No global setting points to an idle port.
	if state.Config.HTTPSMode == "auto" {
		authority, e := rt.store.deviceAuthority(lab.Serial)
		if e != nil {
			return e
		}
		previousFingerprint := state.Fingerprint
		state.Fingerprint, state.ExpiresAt = authority.Fingerprint(), authority.Certificate.NotAfter.UTC().Format(time.RFC3339)
		if state.Certificate == "manual_declared" {
			if previousFingerprint != state.Fingerprint {
				state.Certificate = "manual_required"
				return bad("设备 CA 已更新，请下载新证书，在设备上配置信任后重新确认")
			}
			return nil
		}
		if lease.Certificate != nil {
			present, e := lab.CertificateInstalled(ctx, lease.Certificate, authority.PEM())
			if e != nil {
				return e
			}
			if present {
				state.Certificate = "installed_system"
				return nil
			}
			if e = lab.RestoreCertificate(ctx, lease.Certificate); e != nil {
				return e
			}
			lease.Certificate = nil
			if e = rt.store.saveDeviceEnvironmentLease(lease); e != nil {
				return e
			}
		}
		certificate, e := lab.PlanCertificate(ctx, authority.PEM())
		if e != nil {
			state.Certificate = "manual_required"
			return e
		}
		lease.Certificate = certificate
		if e = rt.store.saveDeviceEnvironmentLease(lease); e != nil {
			return e
		}
		if e = lab.InstallCertificate(ctx, certificate, authority.PEM()); e != nil {
			return e
		}
		if e = rt.store.saveDeviceEnvironmentLease(lease); e != nil {
			return e
		}
		state.Certificate = "installed_system"
	} else {
		state.Certificate = "not_requested"
	}
	return nil
}
func (rt *RuntimeIntegration) restoreDeviceEnvironmentWithLab(ctx context.Context, lab *device.Lab, state *DeviceEnvironment) error {
	if err := rt.restoreWithLab(ctx, lab); err != nil {
		return err
	}
	lease, err := rt.store.deviceEnvironmentLease(lab.Serial)
	if err != nil {
		return err
	}
	uid, e := lab.Command(ctx, "shell", "id", "-u")
	if e != nil {
		return e
	}
	if strings.TrimSpace(string(uid)) != "0" && lab.Emulator && (lease.Certificate != nil || lease.RootOriginal != "") {
		if e = lab.SetRoot(ctx, false); e != nil {
			return e
		}
	}
	if lease.Certificate != nil {
		if e = lab.RestoreCertificate(ctx, lease.Certificate); e != nil {
			return e
		}
		lease.Certificate = nil
		if e = rt.store.saveDeviceEnvironmentLease(lease); e != nil {
			return e
		}
	}
	if lease.VPN != nil {
		if e = lab.RestoreVPNPermission(ctx, lease.VPN); e != nil {
			return e
		}
		lease.VPN = nil
		if e = rt.store.saveDeviceEnvironmentLease(lease); e != nil {
			return e
		}
	}
	if lease.RootOriginal == "shell" {
		if e = lab.SetRoot(ctx, true); e != nil {
			return e
		}
		lease.RootOriginal = ""
		if e = rt.store.saveDeviceEnvironmentLease(lease); e != nil {
			return e
		}
	}
	state.Certificate, state.VPN, state.Proxy, state.Root = "restored", "restored", "idle", "restored"
	return nil
}

func (rt *RuntimeIntegration) closeDeviceEnvironments() {
	rt.environmentMu.Lock()
	jobs := []*deviceEnvironmentJob{}
	for _, j := range rt.environments {
		j.cancel()
		jobs = append(jobs, j)
	}
	rt.environmentMu.Unlock()
	for _, j := range jobs {
		<-j.done
	}
}
func (rt *RuntimeIntegration) recoverDeviceEnvironments(force ...bool) {
	if rt.devices == nil {
		return
	}
	devices, e := rt.store.RegisteredDevices()
	if e != nil {
		return
	}
	desired, bundleErr := companion.Resolve(rt.store.Root)
	for _, d := range devices {
		state, e := rt.store.deviceEnvironment(d.Serial)
		if e == nil && state.Status == "waiting_idle" && !state.Config.Enabled {
			_, _ = rt.requestDeviceEnvironment(d.Serial, true)
			continue
		}
		bundleChanged := bundleErr == nil && state.CompanionAttemptSHA256 != desired.SHA256 && (state.Status == "ready" || state.Status == "needs_attention")
		certificateDue := state.Status == "ready" && state.Config.HTTPSMode == "auto" && certificateRenewalDue(state.ExpiresAt)
		if e == nil && state.Config.Enabled && (bundleChanged || certificateDue || len(force) > 0 && force[0] || state.Status == "not_prepared" || state.Status == "offline" || state.Status == "interrupted" || state.Status == "waiting_idle") {
			_, _ = rt.requestDeviceEnvironment(d.Serial, false)
		}
	}
}

func (rt *RuntimeIntegration) autoRegisterDeviceEnvironment(serial string) {
	state, e := rt.store.deviceEnvironment(serial)
	if e != nil {
		return
	}
	state.Config.Enabled = true
	_ = rt.store.saveDeviceEnvironment(state)
	_, _ = rt.requestDeviceEnvironment(serial, false)
}
func (rt *RuntimeIntegration) wakeDeviceEnvironmentTasks(serial string) error {
	return rt.store.transaction(func(tx *sql.Tx) error {
		rows, e := queueRows(tx)
		if e != nil {
			return e
		}
		for _, q := range rows {
			if q.Status != "waiting_device" {
				continue
			}
			t, e := get[Task](tx, "task", q.TaskID)
			if e != nil {
				return e
			}
			if t.DeviceSerial != serial || t.Status != "waiting_device" {
				continue
			}
			q.Status, q.UpdatedAt = "queued", now()
			setTaskStatus(&t, "queued")
			if e = save(tx, moduleQueueKind, q.ID, q); e != nil {
				return e
			}
			if e = save(tx, "task", t.ID, t); e != nil {
				return e
			}
		}
		if e = bumpQueue(tx); e != nil {
			return e
		}
		return rt.store.dispatchModuleQueue(tx)
	})
}

func (s *Store) confirmDeviceCertificate(serial, fingerprint string) (DeviceEnvironment, error) {
	var state DeviceEnvironment
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		state, err = get[DeviceEnvironment](tx, "device_environment", "environment:"+serial)
		if err != nil {
			return err
		}
		pending := state.Status == "needs_attention" && state.Certificate == "manual_required"
		confirmed := state.Status == "ready" && state.Certificate == "manual_declared"
		if !state.Config.Enabled || state.Config.HTTPSMode != "auto" || !(pending || confirmed) {
			return &Error{409, "此设备当前没有待确认的手动信任配置"}
		}
		record, err := get[taskAuthorityRecord](tx, "device_ca", deviceAuthorityID(serial))
		if err == errNotFound {
			return &Error{409, "缺少设备 CA，请先点「准备 / 修复环境」"}
		}
		if err != nil {
			return err
		}
		if state.Fingerprint != record.Fingerprint || certificateRenewalDue(record.ExpiresAt) {
			return &Error{409, "设备 CA 已更新或即将到期，请先点「准备 / 修复环境」，再下载证书并重新确认"}
		}
		if fingerprint == "" || fingerprint != state.Fingerprint {
			return &Error{409, "确认的 CA 指纹与当前设备不一致，请刷新页面，核对已安装的证书后重新确认"}
		}
		state.Certificate, state.Status, state.Error = "manual_declared", "ready", "用户已确认设备信任，任务仍将核验实际握手"
		state.UpdatedAt = now()
		return save(tx, "device_environment", "environment:"+serial, state)
	})
	return state, err
}

func (rt *RuntimeIntegration) registerDeviceEnvironmentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/devices/{serial}/environment/manual-confirm", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Fingerprint string `json:"fingerprint"`
		}
		if !jsonBody(w, r, &request) {
			return
		}
		serial := r.PathValue("serial")
		registered, e := rt.store.deviceRegistered(serial)
		if e != nil || !registered {
			respond(w, 404, nil, errNotFound)
			return
		}
		rt.environmentMu.Lock()
		if rt.environments[serial] != nil {
			rt.environmentMu.Unlock()
			respond(w, 409, nil, bad("设备环境正在准备，请稍后确认"))
			return
		}
		state, e := rt.store.confirmDeviceCertificate(serial, request.Fingerprint)
		rt.environmentMu.Unlock()
		if e == nil {
			_ = rt.wakeDeviceEnvironmentTasks(serial)
		}
		respond(w, 200, state, e)
	})
	mux.HandleFunc("POST /api/devices/{serial}/environment/verify", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		serial := r.PathValue("serial")
		rt.intelMu.Lock()
		ds := []*runtimeDevice{}
		for _, s := range rt.intelSessions {
			s.mu.Lock()
			if !s.revoked && s.device != nil && s.device.t.DeviceSerial == serial {
				ds = append(ds, s.device)
			}
			s.mu.Unlock()
		}
		rt.intelMu.Unlock()
		if len(ds) == 0 {
			respond(w, 409, nil, bad("当前没有正在借用此设备的采集会话；基础配置会在下次任务握手时核验"))
			return
		}
		ds[0].verifyHTTPS()
		respond(w, 200, ds[0].status(), nil)
	})
	mux.HandleFunc("GET /api/devices/{serial}/environment", func(w http.ResponseWriter, r *http.Request) {
		serial := r.PathValue("serial")
		registered, e := rt.store.deviceRegistered(serial)
		if e != nil || !registered {
			respond(w, 404, nil, errNotFound)
			return
		}
		state, e := rt.store.deviceEnvironment(serial)
		respond(w, 200, state, e)
	})
	mux.HandleFunc("GET /api/devices/{serial}/environment/ca", func(w http.ResponseWriter, r *http.Request) {
		serial := r.PathValue("serial")
		registered, e := rt.store.deviceRegistered(serial)
		if e != nil || !registered {
			respond(w, 404, nil, errNotFound)
			return
		}
		a, e := rt.store.deviceAuthority(serial)
		if e != nil {
			respond(w, 400, nil, e)
			return
		}
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.Header().Set("Content-Disposition", `attachment; filename="baiz-device-ca.pem"`)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(a.PEM())
	})
	mux.HandleFunc("PUT /api/devices/{serial}/environment", func(w http.ResponseWriter, r *http.Request) {
		serial := r.PathValue("serial")
		var config DeviceEnvironmentConfig
		if !jsonBody(w, r, &config) {
			return
		}
		if config.HTTPSMode != "auto" && config.HTTPSMode != "opaque" {
			respond(w, 400, nil, bad("https_mode 须为 auto/opaque"))
			return
		}
		registered, e := rt.store.deviceRegistered(serial)
		if e != nil || !registered {
			respond(w, 404, nil, errNotFound)
			return
		}
		rt.environmentMu.Lock()
		if rt.environments[serial] != nil {
			rt.environmentMu.Unlock()
			respond(w, 409, nil, bad("设备环境正在准备或恢复，请稍后设置"))
			return
		}
		state, e := rt.store.deviceEnvironment(serial)
		if e == nil {
			state.Config = config
			e = rt.store.saveDeviceEnvironment(state)
		}
		rt.environmentMu.Unlock()
		if e == nil {
			state, e = rt.requestDeviceEnvironment(serial, !config.Enabled)
		}
		respond(w, 202, state, e)
	})
	for _, op := range []string{"prepare", "restore"} {
		operation := op
		mux.HandleFunc("POST /api/devices/{serial}/environment/"+operation, func(w http.ResponseWriter, r *http.Request) {
			if !emptyBody(w, r) {
				return
			}
			if operation == "prepare" {
				state, e := rt.store.deviceEnvironment(r.PathValue("serial"))
				if e == nil {
					state.Config.Enabled = true
					_ = rt.store.saveDeviceEnvironment(state)
				}
			}
			state, e := rt.requestDeviceEnvironment(r.PathValue("serial"), operation == "restore")
			respond(w, 202, state, e)
		})
	}
}
