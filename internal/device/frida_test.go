package device

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

// suFridaRunner models a rooted physical device: adbd stays at uid 2000 and
// every root action has to pass through su. Root-required steps are pushed as
// scripts and started as "shell su -c sh <path>"; staging stays with the adb
// shell. This adb build joins shell arguments verbatim, so an inline quoted
// script would be re-parsed by the device shell before su saw it.
type suFridaRunner struct {
	lease        *FridaLease
	version, sum string
	denied       bool
	launched     bool
	calls        []string
	launch       string
	restore      string
}

func (r *suFridaRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	cmd := strings.Join(args[2:], " ")
	r.calls = append(r.calls, cmd)
	binary := r.lease.Directory + "/frida-server"
	switch {
	case cmd == "shell su -c id -u":
		if r.denied {
			return []byte("Permission denied"), fmt.Errorf("exit status 1")
		}
		return []byte("0\n"), nil
	case cmd == "shell mkdir -m 700 "+r.lease.Directory:
		return nil, nil
	case cmd == "shell sh -c 'printf %s "+r.lease.Owner+" > "+r.lease.Directory+"/owner'":
		return nil, nil
	case strings.HasPrefix(cmd, "push ") && args[len(args)-1] == binary:
		if _, err := os.Stat(args[len(args)-2]); err != nil {
			return nil, err
		}
		return nil, nil
	case strings.HasPrefix(cmd, "push ") && args[len(args)-1] == r.lease.Directory+"/launch.sh":
		content, err := os.ReadFile(args[len(args)-2])
		if err != nil {
			return nil, err
		}
		r.launch = string(content)
		return nil, nil
	case strings.HasPrefix(cmd, "push ") && args[len(args)-1] == r.lease.Directory+".restore.sh":
		content, err := os.ReadFile(args[len(args)-2])
		if err != nil {
			return nil, err
		}
		r.restore = string(content)
		return nil, nil
	case cmd == "shell sha256sum "+binary:
		return []byte(r.sum + "  " + binary + "\n"), nil
	case cmd == "shell chmod 700 "+binary:
		return nil, nil
	case cmd == "shell "+binary+" --version":
		return []byte(r.version + "\n"), nil
	case cmd == "shell su -c sh "+r.lease.Directory+"/launch.sh":
		if !strings.Contains(r.launch, "exec "+binary+" -l 127.0.0.1:") || !strings.Contains(r.launch, r.lease.Directory+"/pid") {
			return nil, fmt.Errorf("launch script incomplete: %s", r.launch)
		}
		r.launched = true
		return nil, nil
	case cmd == "shell su -c sh "+r.lease.Directory+".restore.sh":
		if !r.launched {
			return nil, fmt.Errorf("restore ran before launch")
		}
		for _, want := range []string{"BAIZ_FRIDA_RESTORED", r.lease.Owner, r.sum, `"$d/launch.sh"`, `rm -f "$0"`} {
			if !strings.Contains(r.restore, want) {
				return nil, fmt.Errorf("restore script missing %q: %s", want, r.restore)
			}
		}
		r.launched = false
		return []byte("BAIZ_FRIDA_RESTORED"), nil
	case strings.HasPrefix(cmd, "forward --no-rebind tcp:"):
		return nil, nil
	case cmd == "forward --list":
		return []byte(fmt.Sprintf("FA81Z1A03239 tcp:%d tcp:%d\n", r.lease.HostPort, r.lease.DevicePort)), nil
	case strings.HasPrefix(cmd, "forward --remove tcp:"):
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected frida command: %s", cmd)
}

// A rooted physical device must not be rejected just because adb shell is not
// uid 0: the server start and owned cleanup need su, while push staging does
// not, so only the pushed scripts are elevated.
func TestPhysicalFridaInstallAndRestoreUseSu(t *testing.T) {
	lease, err := PlanFrida("17.18.0", strings.Repeat("a", 64), 41001)
	if err != nil {
		t.Fatal(err)
	}
	r := &suFridaRunner{lease: lease, version: "17.18.0", sum: strings.Repeat("a", 64)}
	l := &Lab{manager: &Manager{options: Options{Runner: r}}, Serial: "FA81Z1A03239", binary: "fake-adb"}
	local := t.TempDir() + "/frida-server"
	if err := os.WriteFile(local, []byte("synthetic server"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = l.InstallFrida(ctx, lease, local); err != nil {
		t.Fatal(err)
	}
	if err = l.RestoreFrida(ctx, lease); err != nil {
		t.Fatal(err)
	}
	var probes, elevated int
	for _, call := range r.calls {
		if call == "shell su -c id -u" {
			probes++
			continue
		}
		if strings.Contains(call, "su -c") {
			elevated++
			if !strings.HasPrefix(call, "shell su -c sh /data/local/tmp/baiz-frida-") {
				t.Fatalf("unexpected elevated command: %s", call)
			}
		}
		if strings.Contains(call, "killall") || strings.Contains(call, "pkill") {
			t.Fatalf("global process kill: %s", call)
		}
	}
	if probes != 1 || elevated != 2 {
		t.Fatalf("root probe or elevation count wrong: probes=%d elevated=%d\n%s", probes, elevated, strings.Join(r.calls, "\n"))
	}
}

func TestFridaInstallRefusesWithoutRootGrant(t *testing.T) {
	lease, err := PlanFrida("17.18.0", strings.Repeat("a", 64), 41001)
	if err != nil {
		t.Fatal(err)
	}
	r := &suFridaRunner{lease: lease, version: "17.18.0", sum: strings.Repeat("a", 64), denied: true}
	l := &Lab{manager: &Manager{options: Options{Runner: r}}, Serial: "FA81Z1A03239", binary: "fake-adb"}
	local := t.TempDir() + "/frida-server"
	if err := os.WriteFile(local, []byte("synthetic server"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = l.InstallFrida(context.Background(), lease, local); err == nil || !strings.Contains(err.Error(), "Root") {
		t.Fatal("install without su grant was not refused", err)
	}
	for _, call := range r.calls {
		if strings.HasPrefix(call, "shell mkdir") || strings.HasPrefix(call, "push ") {
			t.Fatal("device mutated without root grant", call)
		}
	}
}

func TestFridaVersionMismatchReportsBothVersions(t *testing.T) {
	lease, err := PlanFrida("17.18.0", strings.Repeat("a", 64), 41001)
	if err != nil {
		t.Fatal(err)
	}
	runner := &suFridaRunner{lease: lease, version: "17.17.0", sum: lease.SHA256}
	lab := &Lab{manager: &Manager{options: Options{Runner: runner}}, Serial: "fixture", binary: "fake-adb"}
	file := t.TempDir() + "/server"
	if err = os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	err = lab.InstallFrida(context.Background(), lease, file)
	if err == nil || !strings.Contains(err.Error(), "本机 17.18.0，Server 17.17.0") || runner.launched {
		t.Fatal(err, runner.launched)
	}
}
