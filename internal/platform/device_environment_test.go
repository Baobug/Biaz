package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"baiz/internal/companion"
	"baiz/internal/device"
	"baiz/internal/traffic"
)

type baselineRunner struct {
	mu                      sync.Mutex
	calls                   []string
	mount, owner, name, sum string
	installed               string
}

func (f *baselineRunner) Run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Join(args, " ") == "devices -l" {
		return []byte("List of devices attached\nemulator-test-execution device model:Synthetic\n"), nil
	}
	key := strings.Join(args[2:], " ")
	f.calls = append(f.calls, key)
	switch {
	case key == "shell getprop":
		return []byte("[ro.product.model]: [Synthetic]\n[ro.build.version.release]: [13]\n[ro.kernel.qemu]: [1]"), nil
	case key == "shell id":
		return []byte("uid=0(root) gid=0(root)"), nil
	case strings.HasPrefix(key, "shell getprop ro.boot.qemu.avd_name"), strings.HasPrefix(key, "shell getprop ro.kernel.qemu.avd_name"), key == "emu avd name":
		return []byte("synthetic"), nil
	case key == "get-state":
		return []byte("device"), nil
	case key == "shell getprop ro.kernel.qemu":
		return []byte("1"), nil
	case key == "shell getprop ro.build.version.sdk":
		return []byte("33"), nil
	case key == "shell id -u":
		return []byte("0"), nil
	case key == "shell am get-current-user":
		return []byte("0"), nil
	case key == "shell pm path com.baiz.capture":
		if f.installed == "" {
			return nil, nil
		}
		return []byte("package:/data/app/baiz/base.apk"), nil
	case key == "shell sha256sum /data/app/baiz/base.apk":
		return []byte(f.installed + "  /data/app/baiz/base.apk"), nil
	case strings.HasPrefix(key, "install -r"):
		raw, err := os.ReadFile(args[len(args)-1])
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		f.installed = hex.EncodeToString(sum[:])
		return []byte("Success"), nil
	case key == "shell dumpsys vpn_management":
		return []byte("VPNs:\n"), nil
	case strings.Contains(key, "appops get"):
		return []byte("ACTIVATE_VPN: allow"), nil
	case key == "reverse --list":
		return nil, nil
	case key == "shell cat /proc/self/mountinfo":
		return []byte(f.mount), nil
	case key == "shell cat /system/etc/security/cacerts/.baiz-owner":
		return []byte(f.owner), nil
	case strings.Contains(key, "sha256sum /system/etc/security/cacerts/"):
		files := strings.Repeat("a", 64) + "  /system/etc/security/cacerts/11111111.0\n"
		if f.mount != "" {
			files += f.sum + "  /system/etc/security/cacerts/" + f.name + "\n"
		}
		return []byte(files), nil
	case key == "shell umount /system/etc/security/cacerts":
		f.mount, f.owner, f.name, f.sum = "", "", "", ""
		return nil, nil
	case strings.HasPrefix(key, "shell rm -rf /data/local/tmp/baiz-ca-"), strings.HasPrefix(key, "shell mkdir -p -m 700 /data/local/tmp/baiz-ca-"):
		return nil, nil
	case args[2] == "push":
		if path.Base(args[4]) != "install.sh" {
			raw, err := os.ReadFile(args[3])
			if err != nil {
				return nil, err
			}
			f.name, f.sum = path.Base(args[4]), fmt.Sprintf("%x", sha256.Sum256(raw))
		}
		return nil, nil
	case strings.HasPrefix(key, "shell sh /data/local/tmp/baiz-ca-"):
		dir := path.Dir(args[4])
		f.owner = strings.TrimPrefix(dir, "/data/local/tmp/baiz-ca-")
		f.mount = "777 1 0:1 " + strings.TrimPrefix(dir, "/data") + "/roots /system/etc/security/cacerts rw - ext4 /dev/test rw\n"
		return nil, nil
	default:
		return nil, fmt.Errorf("unexpected synthetic device command: %s", key)
	}
}
func baselineFixture(t *testing.T) (*RuntimeIntegration, *baselineRunner, string) {
	t.Helper()
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	runner := &baselineRunner{}
	di, e := NewDeviceIntegration(s, "fake-adb", "", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	if e != nil {
		t.Fatal(e)
	}
	rt := NewRuntimeIntegration(s, "fake")
	rt.devices = di
	t.Cleanup(func() { rt.Close(); di.Close() })
	return rt, runner, p.DeviceSerial
}

func TestDeviceAuthoritySharedByDeviceAcrossProjectsAndSealed(t *testing.T) {
	s := testStore(t)
	a, e := s.taskAuthority(Task{ID: "one", ProjectID: "p1", DeviceSerial: "emulator-5554"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := s.taskAuthority(Task{ID: "two", ProjectID: "p2", DeviceSerial: "emulator-5554"})
	if e != nil || !bytes.Equal(a.PEM(), b.PEM()) {
		t.Fatal("CA remained project scoped", e)
	}
	c, e := s.deviceAuthority("emulator-5556")
	if e != nil || bytes.Equal(a.PEM(), c.PEM()) {
		t.Fatal("different devices share CA", e)
	}
	var raw string
	s.transaction(func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT body FROM records WHERE kind='device_ca' LIMIT 1").Scan(&raw)
	})
	if strings.Contains(raw, "PRIVATE KEY") {
		t.Fatal("private key leaked")
	}
	if _, e = s.deviceAuthority("../escape"); e == nil {
		t.Fatal("invalid serial accepted")
	}
}
func TestDevicePreparationInstallsOneBundledCompanionWithoutDeadProxy(t *testing.T) {
	rt, runner, serial := baselineFixture(t)

	state := defaultDeviceEnvironment(serial)
	state.Config.HTTPSMode = "opaque"
	if e := rt.store.saveDeviceEnvironment(state); e != nil {
		t.Fatal(e)
	}
	if _, e := rt.requestDeviceEnvironment(serial, false); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		state, _ = rt.store.deviceEnvironment(serial)
		if state.Status == "ready" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state.Status != "ready" || state.Capture != "installed" || state.UI != "installed" || state.VPN != "authorized" {
		t.Fatal(state)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	installs := 0
	for _, call := range runner.calls {
		if strings.HasPrefix(call, "install ") {
			installs++
		}
		if strings.Contains(call, "com.baiz.ui") {
			t.Fatal("separate helper used", call)
		}
		if strings.Contains(call, "http_proxy") || strings.Contains(call, "am start") {
			t.Fatal("idle setup altered global routing or opened target app", call)
		}
	}
	if installs != 1 || runner.installed != companion.Digest() {
		t.Fatal("unified bundle was not installed exactly once", installs)
	}
}
func TestTaskBorrowsDeviceCAWithoutOwningItsCleanup(t *testing.T) {
	rt, runner, serial := baselineFixture(t)
	authority, e := rt.store.deviceAuthority(serial)
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(authority.PEM())
	owner := strings.Repeat("b", 32)
	lease := &device.CertificateLease{Directory: "/data/local/tmp/baiz-ca-" + owner, Filename: "12345678.0", FileSHA256: hex.EncodeToString(sum[:]), Owner: owner, MountID: "777", Original: map[string]string{}}
	runner.owner, runner.name, runner.sum = owner, lease.Filename, lease.FileSHA256
	runner.mount = "777 1 0:1 /local/tmp/baiz-ca-" + owner + "/roots /system/etc/security/cacerts rw - ext4 /dev/test rw\n"
	if e = rt.store.saveDeviceEnvironmentLease(deviceEnvironmentLease{Serial: serial, Certificate: lease}); e != nil {
		t.Fatal(e)
	}
	lab, e := rt.devices.manager.AcquireLab(context.Background(), serial)
	if e != nil {
		t.Fatal(e)
	}
	defer lab.Close()
	task := testTask(t, rt.store, testProject(t, rt.store), "reverse")
	task.DeviceSerial = serial
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &runtimeDevice{rt: rt, lab: lab, ctx: ctx, cancel: cancel, t: task, capture: &taskTraffic{config: traffic.Config{Authority: authority}}, state: DeviceCaptureState{}}
	if e = d.prepareHTTPS(); e != nil {
		t.Fatal(e)
	}
	if d.state.HTTPS.Certificate != "device_managed" || d.journal.Certificate != nil {
		t.Fatal("task claimed device CA", d.state.HTTPS)
	}
	if e = rt.journal(serial, &deviceJournal{Serial: serial, RunID: "task-run"}); e != nil {
		t.Fatal(e)
	}
	if e = rt.restoreDevice(context.Background(), lab); e != nil {
		t.Fatal(e)
	}
	remaining, e := rt.store.deviceEnvironmentLease(serial)
	if e != nil || remaining.Certificate == nil {
		t.Fatal("task cleanup removed device ownership", e)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for _, call := range runner.calls {
		if strings.Contains(call, "umount") || strings.Contains(call, "rm -rf") {
			t.Fatal("task removed baseline CA", call)
		}
	}
}
func TestDeviceSettingsAndLeasePersistAcrossHostRestart(t *testing.T) {
	s := testStore(t)
	state := defaultDeviceEnvironment("emulator-5554")
	state.Config.AutoRoot = false
	state.Status = "ready"
	if e := s.saveDeviceEnvironment(state); e != nil {
		t.Fatal(e)
	}
	if e := s.saveDeviceEnvironmentLease(deviceEnvironmentLease{Serial: state.Serial, RootOriginal: "shell"}); e != nil {
		t.Fatal(e)
	}
	root := s.Root
	s.Close()
	reopened, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	got, e := reopened.deviceEnvironment(state.Serial)
	if e != nil || got.Config.AutoRoot || got.Status != "ready" {
		t.Fatal(got, e)
	}
	lease, e := reopened.deviceEnvironmentLease(state.Serial)
	if e != nil || lease.RootOriginal != "shell" {
		t.Fatal(lease, e)
	}
}

func awaitDeviceEnvironment(t *testing.T, rt *RuntimeIntegration, serial string) DeviceEnvironment {
	t.Helper()
	rt.environmentMu.Lock()
	job := rt.environments[serial]
	rt.environmentMu.Unlock()
	if job != nil {
		select {
		case <-job.done:
		case <-time.After(3 * time.Second):
			t.Fatal("device environment did not finish")
		}
	}
	state, err := rt.store.deviceEnvironment(serial)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestRegisterAutomaticallyInstallsOneCompanionAndRepairReusesIt(t *testing.T) {
	rt, runner, serial := baselineFixture(t)
	state := defaultDeviceEnvironment(serial)
	state.Config.HTTPSMode = "opaque"
	if err := rt.store.saveDeviceEnvironment(state); err != nil {
		t.Fatal(err)
	}
	h, err := NewHandlerWithIntegrations(rt.store, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: rt.devices, Runtime: rt})
	if err != nil {
		t.Fatal(err)
	}
	if w := call(h, "POST", "/api/devices/"+serial+"/register", `{}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if state = awaitDeviceEnvironment(t, rt, serial); state.Status != "ready" || state.CompanionSHA256 != companion.Digest() {
		t.Fatal(state)
	}
	if _, err = rt.requestDeviceEnvironment(serial, false); err != nil {
		t.Fatal(err)
	}
	if state = awaitDeviceEnvironment(t, rt, serial); state.Status != "ready" {
		t.Fatal(state)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	installs := 0
	for _, cmd := range runner.calls {
		if strings.HasPrefix(cmd, "install ") {
			installs++
		}
	}
	if installs != 1 {
		t.Fatal("repair reinstalled an unchanged helper", installs)
	}
}

func TestNewBundleAutomaticallyRepairsPreviousMissingHelper(t *testing.T) {
	rt, runner, serial := baselineFixture(t)
	state := defaultDeviceEnvironment(serial)
	state.Config.HTTPSMode = "opaque"
	state.Status = "needs_attention"
	state.Error = "缺少旧版组件"
	if err := rt.store.saveDeviceEnvironment(state); err != nil {
		t.Fatal(err)
	}
	rt.recoverDeviceEnvironments()
	state = awaitDeviceEnvironment(t, rt, serial)
	if state.Status != "ready" || state.Error != "" {
		t.Fatal(state)
	}
	runner.mu.Lock()
	runner.installed = ""
	runner.mu.Unlock()
	// Even if the app was removed outside Baiz, the next task preparation repairs
	// it instead of trusting a persisted ready status.
	lab, err := rt.devices.manager.AcquireLab(context.Background(), serial)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	if _, err = rt.ensureDeviceCompanion(context.Background(), lab); err != nil {
		t.Fatal(err)
	}
}

func expiringDeviceBaseline(t *testing.T, rt *RuntimeIntegration, serial string) (DeviceEnvironment, *traffic.Authority) {
	t.Helper()
	authority, err := rt.store.deviceAuthority(serial)
	if err != nil {
		t.Fatal(err)
	}
	old := replaceCA(t, rt.store, "device_ca", deviceAuthorityID(serial), authority, time.Now().Add(time.Hour))
	state := defaultDeviceEnvironment(serial)
	state.Status = "ready"
	state.CompanionAttemptSHA256 = companion.Digest()
	state.Fingerprint = old.Fingerprint()
	state.ExpiresAt = old.Certificate.NotAfter.UTC().Format(time.RFC3339)
	return state, old
}

func (f *baselineRunner) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func TestRecoveryRefreshesReadyDeviceWithExpiringCA(t *testing.T) {
	rt, runner, serial := baselineFixture(t)
	state, old := expiringDeviceBaseline(t, rt, serial)
	state.Certificate = "installed_system"
	if err := rt.store.saveDeviceEnvironment(state); err != nil {
		t.Fatal(err)
	}
	owner := strings.Repeat("c", 32)
	lease := &device.CertificateLease{
		Directory: "/data/local/tmp/baiz-ca-" + owner, Owner: owner, MountID: "777",
		Filename: "12345678.0", FileSHA256: fmt.Sprintf("%x", sha256.Sum256(old.PEM())),
		Original: map[string]string{"11111111.0": strings.Repeat("a", 64)},
	}
	runner.owner, runner.name, runner.sum = owner, lease.Filename, lease.FileSHA256
	runner.mount = "777 1 0:1 /local/tmp/baiz-ca-" + owner + "/roots /system/etc/security/cacerts rw - ext4 /dev/test rw\n"
	if err := rt.store.saveDeviceEnvironmentLease(deviceEnvironmentLease{Serial: serial, Certificate: lease}); err != nil {
		t.Fatal(err)
	}

	rt.recoverDeviceEnvironments()
	state = awaitDeviceEnvironment(t, rt, serial)
	end, err := time.Parse(time.RFC3339, state.ExpiresAt)
	if err != nil || state.Status != "ready" || state.Certificate != "installed_system" || state.Fingerprint == old.Fingerprint() || time.Until(end) < 6*24*time.Hour {
		t.Fatal("device did not finish rotation", state)
	}
	fresh, err := rt.store.deviceAuthority(serial)
	if err != nil || state.Fingerprint != fresh.Fingerprint() {
		t.Fatal("device and stored CA fingerprints differ", err)
	}
	remaining, err := rt.store.deviceEnvironmentLease(serial)
	if err != nil || remaining.Certificate == nil || remaining.Certificate.Owner == owner || remaining.Certificate.FileSHA256 != fmt.Sprintf("%x", sha256.Sum256(fresh.PEM())) {
		t.Fatal("renewed certificate lease was not recorded", remaining, err)
	}
	calls := runner.commands()
	if !slices.Contains(calls, "shell umount /system/etc/security/cacerts") || !slices.Contains(calls, "shell rm -rf "+lease.Directory) || runner.owner != remaining.Certificate.Owner || runner.sum != remaining.Certificate.FileSHA256 {
		t.Fatal("old lease was not released or new certificate was not installed", calls)
	}
	rt.recoverDeviceEnvironments()
	awaitDeviceEnvironment(t, rt, serial)
	if len(runner.commands()) != len(calls) {
		t.Fatal("fresh baseline was re-prepared")
	}
}

func TestOpaqueDeviceSkipsCertificateRecovery(t *testing.T) {
	rt, runner, serial := baselineFixture(t)
	state, _ := expiringDeviceBaseline(t, rt, serial)
	state.Config.HTTPSMode, state.Certificate = "opaque", "not_requested"
	if err := rt.store.saveDeviceEnvironment(state); err != nil {
		t.Fatal(err)
	}
	before := len(runner.commands())
	rt.recoverDeviceEnvironments()
	awaitDeviceEnvironment(t, rt, serial)
	if len(runner.commands()) != before {
		t.Fatal("opaque baseline was re-prepared on CA expiry")
	}
}

func TestRenewedManualCARequiresConfirmationForNewFingerprint(t *testing.T) {
	rt, _, serial := baselineFixture(t)
	state, old := expiringDeviceBaseline(t, rt, serial)
	state.Certificate = "manual_declared"
	if err := rt.store.saveDeviceEnvironment(state); err != nil {
		t.Fatal(err)
	}
	h, err := NewHandlerWithIntegrations(rt.store, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: rt.devices, Runtime: rt})
	if err != nil {
		t.Fatal(err)
	}
	confirm := func(fingerprint string, wantStatus int) {
		t.Helper()
		w := call(h, "POST", "/api/devices/"+serial+"/environment/manual-confirm", fmt.Sprintf(`{"fingerprint":%q}`, fingerprint))
		if w.Code != wantStatus {
			t.Fatalf("confirm status %d, want %d: %s", w.Code, wantStatus, w.Body)
		}
	}

	// Download can renew the stored CA before the environment has seen the change.
	if w := call(h, "GET", "/api/devices/"+serial+"/environment/ca", ""); w.Code != 200 || bytes.Equal(old.PEM(), w.Body.Bytes()) {
		t.Fatal("device download did not renew the certificate", w.Code)
	}
	confirm(old.Fingerprint(), 409)
	rt.recoverDeviceEnvironments()
	state = awaitDeviceEnvironment(t, rt, serial)
	if state.Status != "needs_attention" || state.Certificate != "manual_required" || state.Fingerprint == old.Fingerprint() {
		t.Fatal("manual declaration carried over to the renewed CA", state)
	}
	confirm(old.Fingerprint(), 409)
	confirm("", 409)
	confirm(state.Fingerprint, 200)
	if _, err := rt.requestDeviceEnvironment(serial, false); err != nil {
		t.Fatal(err)
	}
	got := awaitDeviceEnvironment(t, rt, serial)
	if got.Status != "ready" || got.Certificate != "manual_declared" || got.Fingerprint != state.Fingerprint {
		t.Fatal("matching manual confirmation was not retained", got)
	}
}
