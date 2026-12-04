package device

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type memoryRegistry struct {
	mu      sync.Mutex
	devices map[string]Device
	saves   int
}

func (r *memoryRegistry) List(ctx context.Context) ([]Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	records := []Device{}
	for _, d := range r.devices {
		records = append(records, d)
	}
	return records, nil
}
func (r *memoryRegistry) Save(ctx context.Context, d Device) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.devices[d.Serial] = d
	r.saves++
	return nil
}

type fakeRunner struct {
	mu                         sync.Mutex
	serial, state, qemu, avd   string
	connected, root, neverRoot bool
	rootFailure                string
	rootError                  error
	rootDelay                  time.Duration
	block                      string
	packages                   string
	calls                      [][]string
	roots, unroots             int
	rootStarted                chan struct{}
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{serial: "emulator-5554", state: "device", qemu: "1", avd: "demo-avd", connected: true}
}
func (f *fakeRunner) Run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string{binary}, args...))
	key := strings.Join(args, " ")
	if key == f.block {
		f.mu.Unlock()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if key == "-list-avds" {
		f.mu.Unlock()
		return []byte("demo-avd\nidle_avd\n"), nil
	}
	if key == "devices -l" {
		output := "List of devices attached\n"
		if f.connected {
			output += fmt.Sprintf("%s %s product:sdk model:Pixel_Demo\n", f.serial, f.state)
		}
		f.mu.Unlock()
		return []byte(output), nil
	}
	if len(args) < 3 || args[0] != "-s" || args[1] != f.serial {
		f.mu.Unlock()
		return nil, fmt.Errorf("unexpected command: %s", key)
	}
	command := strings.Join(args[2:], " ")
	switch command {
	case "get-state":
		state, connected := f.state, f.connected
		f.mu.Unlock()
		if !connected {
			return []byte("device not found"), errors.New("device not found")
		}
		if state != "device" {
			return []byte(state), errors.New(state)
		}
		return []byte(state), nil
	case "shell getprop":
		output := fmt.Sprintf("[ro.product.model]: [Pixel Demo]\n[ro.build.version.release]: [16]\n[ro.kernel.qemu]: [%s]\n", f.qemu)
		f.mu.Unlock()
		return []byte(output), nil
	case "shell getprop ro.kernel.qemu":
		qemu := f.qemu
		f.mu.Unlock()
		return []byte(qemu + "\n"), nil
	case "shell getprop ro.boot.qemu.avd_name", "shell getprop ro.kernel.qemu.avd_name", "emu avd name":
		name := f.avd
		f.mu.Unlock()
		return []byte(name + "\n"), nil
	case "shell id":
		root := f.root
		f.mu.Unlock()
		if root {
			return []byte("uid=0(root) gid=0(root)\n"), nil
		}
		return []byte("uid=2000(shell) gid=2000(shell)\n"), nil
	case "shell pm list packages -3":
		packages := f.packages
		f.mu.Unlock()
		return []byte(packages), nil
	case "root", "unroot":
		if command == "root" {
			f.roots++
		} else {
			f.unroots++
		}
		delay, failure, runErr := f.rootDelay, f.rootFailure, f.rootError
		started := f.rootStarted
		f.mu.Unlock()
		if started != nil {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if failure != "" || runErr != nil {
			return []byte(failure), runErr
		}
		f.mu.Lock()
		if !f.neverRoot {
			f.root = command == "root"
		}
		f.mu.Unlock()
		return []byte("restarting adbd\n"), nil
	default:
		f.mu.Unlock()
		return nil, fmt.Errorf("unexpected command: %s", key)
	}
}
func (f *fakeRunner) counts() (int, int)      { f.mu.Lock(); defer f.mu.Unlock(); return f.roots, f.unroots }
func (f *fakeRunner) callCount() int          { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }
func (f *fakeRunner) setConnected(value bool) { f.mu.Lock(); defer f.mu.Unlock(); f.connected = value }

type fakeProcess struct{ done chan error }

func (p *fakeProcess) Done() <-chan error { return p.done }

type fakeLauncher struct {
	mu      sync.Mutex
	calls   [][]string
	process *fakeProcess
	err     error
}

func (l *fakeLauncher) Start(binary string, args ...string) (Process, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, append([]string{binary}, args...))
	if l.err != nil {
		return nil, l.err
	}
	if l.process == nil {
		l.process = &fakeProcess{done: make(chan error, 1)}
	}
	return l.process, nil
}
func (l *fakeLauncher) count() int { l.mu.Lock(); defer l.mu.Unlock(); return len(l.calls) }
func setup(t *testing.T) (*Manager, *fakeRunner, *memoryRegistry, *fakeLauncher) {
	t.Helper()
	runner := newFakeRunner()
	registry := &memoryRegistry{devices: map[string]Device{runner.serial: {Serial: runner.serial, Platform: "android", State: "online", Emulator: true, RootStatus: "shell", Registered: true}}}
	launcher := &fakeLauncher{}
	m := NewManager(registry, Options{Runner: runner, Launcher: launcher, Resolver: func(tool, configured string) (string, error) { return "fake-" + tool, nil }, CommandTimeout: 100 * time.Millisecond, RootTimeout: 500 * time.Millisecond, PollInterval: time.Millisecond, LaunchTimeout: 300 * time.Millisecond})
	t.Cleanup(func() { m.Close() })
	return m, runner, registry, launcher
}
func errorStatus(err error) int {
	var problem *Error
	if errors.As(err, &problem) {
		return problem.Status
	}
	return 0
}
func TestConstructionAndCloseDoNotProbeTools(t *testing.T) {
	registry := &memoryRegistry{devices: map[string]Device{}}
	calls := 0
	m := NewManager(registry, Options{Resolver: func(tool, configured string) (string, error) { calls++; return "", errors.New("missing") }})
	if calls != 0 {
		t.Fatal("construction resolved tool")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("close resolved tool")
	}
}
func TestReadOnlyInventoryAndRegistration(t *testing.T) {
	m, runner, registry, _ := setup(t)
	registry.mu.Lock()
	registry.devices = map[string]Device{}
	registry.mu.Unlock()
	inventory, err := m.Inventory(context.Background())
	if err != nil || !inventory.ADBAvailable || len(inventory.Devices) != 1 {
		t.Fatal("inventory failed", err, inventory)
	}
	d := inventory.Devices[0]
	if d.Registered || !d.Emulator || d.Model != "Pixel Demo" || d.AndroidVersion != "16" || d.RootStatus != "shell" {
		t.Fatal("wrong live discovery", d)
	}
	if a, b := runner.counts(); a != 0 || b != 0 {
		t.Fatal("read-only discovery changed root")
	}
	registered, err := m.Register(context.Background(), runner.serial)
	if err != nil || !registered.Registered || registered.AVDName != runner.avd || registered.DeviceName != "Pixel Demo" {
		t.Fatal("registration failed", err)
	}
	inventory, err = m.Inventory(context.Background())
	if err != nil || !inventory.Devices[0].Registered {
		t.Fatal("registration not durable in registry", err)
	}
	runner.setConnected(false)
	inventory, err = m.Inventory(context.Background())
	if err != nil || len(inventory.Devices) != 1 || inventory.Devices[0].State != "offline" || inventory.Devices[0].RootStatus != "unknown" || inventory.Devices[0].AVDName != runner.avd {
		t.Fatal("missing registered device disappeared", err, inventory)
	}
}
func TestRootUnrootIdempotentAndNoSu(t *testing.T) {
	m, runner, registry, _ := setup(t)
	for _, unroot := range []bool{false, false, true, true} {
		d, err := m.SetRoot(context.Background(), runner.serial, unroot)
		if err != nil {
			t.Fatal(err)
		}
		want := "root"
		if unroot {
			want = "shell"
		}
		if d.RootStatus != want || !d.Registered || !d.Emulator {
			t.Fatal("root switch returned false state", d)
		}
	}
	roots, unroots := runner.counts()
	if roots != 1 || unroots != 1 {
		t.Fatal("switch not idempotent", roots, unroots)
	}
	registry.mu.Lock()
	if registry.devices[runner.serial].RootStatus != "shell" {
		t.Fatal("snapshot not refreshed")
	}
	registry.mu.Unlock()
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for _, call := range runner.calls {
		for _, arg := range call {
			if arg == "su" || arg == "-c" {
				t.Fatal("unexpected privilege workaround")
			}
		}
	}
}
func TestRootRejectsRealPhoneUnauthorizedOfflineAndUnregistered(t *testing.T) {
	for _, test := range []struct {
		name, state, qemu string
		registered        bool
		status            int
	}{{"real-phone", "device", "0", true, 403}, {"unauthorized", "unauthorized", "1", true, 409}, {"offline", "offline", "1", true, 409}, {"unregistered", "device", "1", false, 403}} {
		t.Run(test.name, func(t *testing.T) {
			m, runner, registry, _ := setup(t)
			runner.state = test.state
			runner.qemu = test.qemu
			if !test.registered {
				registry.devices = map[string]Device{}
			}
			for _, unroot := range []bool{false, true} {
				_, err := m.SetRoot(context.Background(), runner.serial, unroot)
				if errorStatus(err) != test.status {
					t.Fatal("unexpected refusal", err)
				}
			}
			if roots, unroots := runner.counts(); roots != 0 || unroots != 0 {
				t.Fatal("refused device received root/unroot")
			}
		})
	}
}
func TestRootUsesLiveQemuRatherThanRegistryFlag(t *testing.T) {
	m, runner, registry, _ := setup(t)
	registry.mu.Lock()
	d := registry.devices[runner.serial]
	d.Emulator = false
	registry.devices[runner.serial] = d
	registry.mu.Unlock()
	result, err := m.SetRoot(context.Background(), runner.serial, false)
	if err != nil || !result.Emulator || result.RootStatus != "root" {
		t.Fatal("live emulator not recognized", err)
	}
}
func TestRootProductionBuildAndCommandFailureAreNotSuccess(t *testing.T) {
	for _, test := range []struct {
		name, output string
		err          error
	}{{"production", "adbd cannot run as root in production builds", nil}, {"transport", "error: connection reset", errors.New("exit status 1")}} {
		t.Run(test.name, func(t *testing.T) {
			m, runner, registry, _ := setup(t)
			runner.rootFailure = test.output
			runner.rootError = test.err
			_, err := m.SetRoot(context.Background(), runner.serial, false)
			if errorStatus(err) != 502 || !strings.Contains(err.Error(), test.output) {
				t.Fatal("lost actual failure reason", err)
			}
			registry.mu.Lock()
			defer registry.mu.Unlock()
			if registry.devices[runner.serial].RootStatus != "shell" {
				t.Fatal("failure forged root snapshot")
			}
		})
	}
}
func TestRootTimeoutAndCommandDeadline(t *testing.T) {
	for _, block := range []bool{false, true} {
		t.Run(fmt.Sprintf("blocked_command_%v", block), func(t *testing.T) {
			m, runner, _, _ := setup(t)
			m.options.RootTimeout = 25 * time.Millisecond
			if block {
				m.options.CommandTimeout = 5 * time.Millisecond
				runner.block = "-s " + runner.serial + " get-state"
			} else {
				runner.neverRoot = true
			}
			started := time.Now()
			_, err := m.SetRoot(context.Background(), runner.serial, false)
			if errorStatus(err) != 504 || time.Since(started) > 500*time.Millisecond {
				t.Fatal("root deadline not enforced", err, time.Since(started))
			}
		})
	}
}
func TestRootPerDeviceExclusionAndCancelableLockWait(t *testing.T) {
	m, runner, _, _ := setup(t)
	runner.rootDelay = 30 * time.Millisecond
	runner.rootStarted = make(chan struct{}, 1)
	first := make(chan error, 1)
	go func() { _, err := m.SetRoot(context.Background(), runner.serial, false); first <- err }()
	<-runner.rootStarted
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Millisecond)
	defer cancel()
	if _, err := m.SetRoot(ctx, runner.serial, false); errorStatus(err) != 504 {
		t.Fatal("lock waiter ignored deadline", err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.SetRoot(context.Background(), runner.serial, false); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if roots, _ := runner.counts(); roots != 1 {
		t.Fatal("concurrent clicks reissued root", roots)
	}
}
func TestInvalidSerialNeverReachesTools(t *testing.T) {
	m, runner, _, _ := setup(t)
	for _, serial := range []string{"", "-s", "a b", "a;id", "a/../../b", strings.Repeat("x", 129)} {
		if _, err := m.SetRoot(context.Background(), serial, false); errorStatus(err) != 400 {
			t.Fatal("serial accepted", serial)
		}
		if _, err := m.Register(context.Background(), serial); errorStatus(err) != 400 {
			t.Fatal("register serial accepted", serial)
		}
	}
	if runner.callCount() != 0 {
		t.Fatal("invalid serial reached tools")
	}
}
func TestMissingToolsShowActualErrorWithoutExecution(t *testing.T) {
	m, runner, _, _ := setup(t)
	m.options.Resolver = func(tool, configured string) (string, error) { return "", fmt.Errorf("missing fake %s SDK", tool) }
	inventory, err := m.Inventory(context.Background())
	if err != nil || inventory.ADBAvailable || !strings.Contains(inventory.ADBError, "missing fake adb SDK") {
		t.Fatal("missing tool concealed", err, inventory)
	}
	local := m.LocalEmulators(context.Background())
	if local.Available || !strings.Contains(local.Error, "missing fake emulator SDK") {
		t.Fatal("missing SDK concealed", local)
	}
	if runner.callCount() != 0 {
		t.Fatal("missing SDK invoked runner")
	}
}
func TestToolResolverOnlyChecksExecutableFiles(t *testing.T) {
	name := "fake-adb"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("fake-not-an-executed-program"), 0700); err != nil {
		t.Fatal(err)
	}
	resolved, err := resolveTool("adb", path)
	if err != nil || resolved != path {
		t.Fatal("executable path resolution", err)
	}
	if _, err = resolveTool("adb", path+"missing"); err == nil {
		t.Fatal("missing configured binary accepted")
	}
}
func TestIdentityRequiresActualUIDPrefix(t *testing.T) {
	for output, want := range map[string]string{"uid=0(root) gid=0": "root", "uid=2000(shell) gid=2000": "shell", "not uid=0": "unknown", "uid=0evil": "unknown", "": "unknown"} {
		if got := identity([]byte(output)); got != want {
			t.Fatal(output, got, want)
		}
	}
}

func TestListPackagesParsesThirdPartyOutput(t *testing.T) {
	m, runner, _, _ := setup(t)
	runner.mu.Lock()
	runner.packages = "package:com.example.app\r\npackage:com.other.pkg\r\n" +
		"package:com.example.app\r\n\r\nnot a package line\npackage:bad name\n" +
		"package:com.third.app\r\n"
	runner.mu.Unlock()
	packages, err := m.ListPackages(context.Background(), runner.serial)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"com.example.app", "com.other.pkg", "com.third.app"}
	if len(packages) != len(want) {
		t.Fatal(packages)
	}
	for i, name := range want {
		if packages[i] != name {
			t.Fatal(packages)
		}
	}
}

func TestListPackagesRejectsOversizedListing(t *testing.T) {
	m, runner, _, _ := setup(t)
	output := &strings.Builder{}
	for i := 0; i < 520; i++ {
		fmt.Fprintf(output, "package:com.example.app%04d\n", i)
	}
	runner.mu.Lock()
	runner.packages = output.String()
	runner.mu.Unlock()
	if _, err := m.ListPackages(context.Background(), runner.serial); errorStatus(err) != 502 {
		t.Fatal(err)
	}
}

func TestListPackagesRequiresRegistrationAndOnlineDevice(t *testing.T) {
	m, runner, _, _ := setup(t)
	if _, err := m.ListPackages(context.Background(), "emulator-9999"); errorStatus(err) != 403 {
		t.Fatal(err)
	}
	if _, err := m.ListPackages(context.Background(), "bad serial!"); errorStatus(err) != 400 {
		t.Fatal(err)
	}
	runner.setConnected(false)
	if _, err := m.ListPackages(context.Background(), runner.serial); errorStatus(err) != 409 {
		t.Fatal(err)
	}
}

func TestPhysicalDeviceNameDoesNotProbeAVD(t *testing.T) {
	m, runner, _, _ := setup(t)
	runner.qemu = "0"
	runner.serial = "physical-123"
	device, err := m.Register(context.Background(), runner.serial)
	if err != nil || device.Emulator || device.AVDName != "" || device.DeviceName != "Pixel Demo" {
		t.Fatal(device, err)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	for _, call := range runner.calls {
		if strings.Contains(strings.Join(call, " "), "avd") {
			t.Fatal("queried emulator identity for physical device", call)
		}
	}
}
