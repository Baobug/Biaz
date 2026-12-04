package platform

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"baiz/internal/device"
)

type routeDeviceRunner struct {
	mu      sync.Mutex
	root    bool
	changes int
}

type closingRootRunner struct {
	base    *routeDeviceRunner
	entered chan struct{}
}

func (f *closingRootRunner) Run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	if strings.Join(args, " ") == "-s emulator-5554 root" {
		close(f.entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.base.Run(ctx, binary, args...)
}

func TestDeviceCloseWaitsForCancelledRootAuditBeforeDatabaseClose(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	runner := &closingRootRunner{base: &routeDeviceRunner{}, entered: make(chan struct{})}
	integration, err := NewDeviceIntegration(s, "fake-adb", "fake-emulator", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer integration.Close()
	h, err := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: integration})
	if err != nil {
		t.Fatal(err)
	}
	if r := call(h, "POST", "/api/devices/emulator-5554/register", `{"project_id":"`+p.ID+`"}`); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	result := make(chan int, 1)
	go func() {
		r := call(h, "POST", "/api/devices/emulator-5554/root", `{"project_id":"`+p.ID+`","unroot":false}`)
		result <- r.Code
	}()
	select {
	case <-runner.entered:
	case <-time.After(time.Second):
		t.Fatal("root did not start")
	}
	if err = integration.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-result:
		if code < 400 {
			t.Fatal("cancelled root claimed success")
		}
	case <-time.After(time.Second):
		t.Fatal("Close returned while root handler still active")
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		records, e := list[deviceAction](tx, "device_action")
		if e != nil {
			return e
		}
		if len(records) != 1 || records[0].Status != "failure" || records[0].CompletedAt == "" {
			t.Fatal("root audit not completed before close", records)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *routeDeviceRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	all := strings.Join(args, " ")
	if all == "devices -l" {
		return []byte("List of devices attached\nemulator-5554 device product:fake model:Fake_Emulator\nphone-1 device model:Fake_Phone\n"), nil
	}
	if len(args) < 3 {
		return nil, fmt.Errorf("unexpected fake args")
	}
	serial, command := args[1], strings.Join(args[2:], " ")
	switch command {
	case "get-state":
		return []byte("device"), nil
	case "shell getprop":
		q := "0"
		if serial == "emulator-5554" {
			q = "1"
		}
		return []byte("[ro.product.model]: [Synthetic]\n[ro.build.version.release]: [15]\n[ro.kernel.qemu]: [" + q + "]"), nil
	case "shell getprop ro.kernel.qemu":
		if serial == "emulator-5554" {
			return []byte("1"), nil
		}
		return []byte("0"), nil
	case "shell id":
		if f.root && serial == "emulator-5554" {
			return []byte("uid=0(root) gid=0(root)"), nil
		}
		return []byte("uid=2000(shell) gid=2000(shell)"), nil
	case "root":
		f.root = true
		f.changes++
		return []byte("restarting adbd as root"), nil
	case "unroot":
		f.root = false
		f.changes++
		return []byte("restarting adbd as non root"), nil
	}
	return nil, fmt.Errorf("unexpected fake command %s", command)
}
func TestDeviceProjectBindingRootAuditAndPhysicalPhoneRefusal(t *testing.T) {
	s := testStore(t)
	a := testProject(t, s)
	b, err := s.CreateProject("B", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	runner := &routeDeviceRunner{}
	integration, err := NewDeviceIntegration(s, "fake-adb", "fake-emulator", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }, RootTimeout: time.Second, PollInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer integration.Close()
	h, err := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: integration})
	if err != nil {
		t.Fatal(err)
	}
	for _, serial := range []string{"emulator-5554", "phone-1"} {
		if r := call(h, "POST", "/api/devices/"+serial+"/register", `{"project_id":"`+a.ID+`"}`); r.Code != 200 {
			t.Fatal(r.Code, r.Body)
		}
	}
	if r := call(h, "POST", "/api/devices/emulator-5554/root", `{"project_id":"`+b.ID+`","unroot":false}`); r.Code != 200 {
		t.Fatal("foreign device root", r.Code, r.Body)
	}
	if runner.changes != 1 {
		t.Fatal("shared device did not execute once")
	}
	if r := call(h, "POST", "/api/devices/emulator-5554/root", `{"project_id":"`+a.ID+`","unroot":false}`); r.Code != 200 || !strings.Contains(r.Body.String(), `"root_status":"root"`) {
		t.Fatal(r.Code, r.Body)
	}
	if r := call(h, "POST", "/api/devices/phone-1/root", `{"project_id":"`+a.ID+`","unroot":false}`); r.Code != 403 {
		t.Fatal("physical phone allowed", r.Code, r.Body)
	}
	if runner.changes != 1 {
		t.Fatal("physical phone or foreign context reached root")
	}
	if r := call(h, "POST", "/api/devices/emulator-5554/root", `{"project_id":"`+a.ID+`","unroot":true}`); r.Code != 200 || runner.changes != 2 {
		t.Fatal("unroot failed", r.Code, r.Body)
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		records, err := list[deviceAction](tx, "device_action")
		if err != nil {
			return err
		}
		if len(records) != 4 {
			t.Fatal("missing audit records", records)
		}
		for _, record := range records {
			if (record.ProjectID != a.ID && record.ProjectID != b.ID) || record.Status == "requested" {
				t.Fatal("unowned or incomplete audit", record)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	view, err := s.StateFor(b.ID, "")
	if err != nil || len(view.Devices) != 2 {
		t.Fatal("global registration missing", view.Devices, err)
	}
	view, err = s.StateFor(a.ID, "")
	if err != nil || len(view.Devices) != 2 {
		t.Fatal("registered devices not in project", err)
	}
}
