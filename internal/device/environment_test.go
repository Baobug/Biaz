package device

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

type environmentRunner struct {
	mode, owner, forward string
	calls                []string
	defaultDetail        bool
}

func (r *environmentRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	key := strings.Join(args[2:], " ")
	r.calls = append(r.calls, key)
	switch {
	case key == "shell am get-current-user":
		return []byte("0"), nil
	case key == "shell dumpsys vpn_management":
		return []byte("VPNs:\n  0: " + r.owner + "\n"), nil
	case key == "shell dumpsys connectivity":
		return []byte("No active networks"), nil
	case strings.Contains(key, "appops get"):
		if r.mode == "default" {
			if r.defaultDetail {
				return []byte("No operations.\nDefault mode: ignore"), nil
			}
			return []byte("No operations."), nil
		}
		return []byte("ACTIVATE_VPN: " + r.mode + "; time=123"), nil
	case strings.Contains(key, "appops set"):
		r.mode = args[len(args)-1]
		return nil, nil
	case key == "forward --list":
		return []byte(r.forward), nil
	case strings.HasPrefix(key, "forward --remove"):
		r.forward = ""
		return nil, nil
	case strings.HasPrefix(key, "push "):
		return nil, nil
	case strings.HasPrefix(key, "shell sh /data/local/tmp/baiz-frida-"):
		return []byte("BAIZ_FRIDA_RESTORED"), nil
	case strings.Contains(key, "BAIZ_FRIDA_RESTORED"):
		return []byte("BAIZ_FRIDA_RESTORED"), nil
	default:
		return nil, fmt.Errorf("unexpected fixture command: %s", key)
	}
}
func TestVPNDefaultDetailAndInterruptedGrantAreRecoverable(t *testing.T) {
	r := &environmentRunner{mode: "default", owner: "com.baiz.capture", defaultDetail: true}
	l := environmentLab(r)
	ctx := context.Background()
	lease, err := l.PlanVPNPermission(ctx)
	if err != nil || lease == nil || lease.Original != "default" {
		t.Fatal(lease, err)
	}
	if err = l.ApplyVPNPermission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if err = l.ApplyVPNPermission(ctx, lease); err != nil {
		t.Fatal("interrupted grant not resumable", err)
	}
	if err = l.RestoreVPNPermission(ctx, lease); err != nil || r.mode != "default" {
		t.Fatal("original unset operation not restored", err)
	}
}
func environmentLab(r *environmentRunner) *Lab {
	return &Lab{manager: &Manager{options: Options{Runner: r}}, Serial: "emulator-5554", Emulator: true, binary: "fake-adb"}
}

func TestVPNAuthorizationLeaseRestoresOnlyTaskChanges(t *testing.T) {
	ctx := context.Background()
	for _, original := range []string{"default", "allow", "ignore", "deny"} {
		t.Run(original, func(t *testing.T) {
			r := &environmentRunner{mode: original, owner: "[Legacy VPN]"}
			l := environmentLab(r)
			lease, err := l.PlanVPNPermission(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if original == "allow" {
				if lease != nil {
					t.Fatal("existing permission became task-owned")
				}
				return
			}
			if err = l.ApplyVPNPermission(ctx, lease); err != nil || r.mode != "allow" {
				t.Fatal(err, r.mode)
			}
			if err = l.RestoreVPNPermission(ctx, lease); err != nil || r.mode != original {
				t.Fatal(err, r.mode)
			}
			if err = l.RestoreVPNPermission(ctx, lease); err != nil {
				t.Fatal("restore not idempotent", err)
			}
		})
	}
}
func TestVPNAuthorizationDoesNotReplaceForeignVPNOrLaterUserChange(t *testing.T) {
	ctx := context.Background()
	r := &environmentRunner{mode: "default", owner: "com.example.vpn"}
	l := environmentLab(r)
	if _, err := l.PlanVPNPermission(ctx); err == nil {
		t.Fatal("foreign VPN replaced")
	}
	for _, call := range r.calls {
		if strings.Contains(call, "appops set") {
			t.Fatal("foreign VPN permission mutated")
		}
	}
	r.owner = "[Legacy VPN]"
	lease, err := l.PlanVPNPermission(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.ApplyVPNPermission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	r.mode = "deny"
	if err = l.RestoreVPNPermission(ctx, lease); err == nil || r.mode != "deny" {
		t.Fatal("later user change overwritten", err)
	}
	l.Emulator = false
	if _, err = l.PlanVPNPermission(ctx); err == nil {
		t.Fatal("physical-device permission automated")
	}
}
func TestFridaCleanupRejectsForeignForwardAndNeverUsesGlobalProcessKill(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			lease, err := PlanFrida("17.18.0", strings.Repeat("a", 64), 41001)
			if err != nil {
				t.Fatal(err)
			}
			remote := lease.DevicePort
			if changed {
				remote++
			}
			r := &environmentRunner{forward: fmt.Sprintf("emulator-5554 tcp:41001 tcp:%d\n", remote)}
			err = environmentLab(r).RestoreFrida(context.Background(), lease)
			if (err != nil) != changed {
				t.Fatal(err)
			}
			for _, call := range r.calls {
				if strings.Contains(call, "killall") || strings.Contains(call, "pkill") || strings.Contains(call, "remove-all") {
					t.Fatal("global cleanup", call)
				}
				if changed && (strings.Contains(call, "--remove") || strings.Contains(call, "kill -TERM")) {
					t.Fatal("foreign mapping was touched")
				}
			}
			if !changed && r.forward != "" {
				t.Fatal("owned mapping left behind")
			}
		})
	}
}

func TestLabRootSharesExistingSerialLease(t *testing.T) {
	runner := newFakeRunner()
	registry := &memoryRegistry{devices: map[string]Device{runner.serial: {Serial: runner.serial, Registered: true}}}
	manager := NewManager(registry, Options{ADBBinary: "fake-adb", Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	defer manager.Close()
	lab, err := manager.AcquireLab(context.Background(), runner.serial)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	if err = lab.SetRoot(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err = lab.SetRoot(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if runner.roots != 1 || runner.unroots != 1 {
		t.Fatal("Lab root/unroot did not roundtrip", runner.roots, runner.unroots)
	}
}
