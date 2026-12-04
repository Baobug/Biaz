package device

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type catalogRunner struct {
	base        *fakeRunner
	unavailable bool
}

func (f *catalogRunner) Run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	cmd := strings.Join(args[2:], " ")
	if cmd == "shell pm path com.baiz.capture" {
		return []byte("package:/data/app/companion/base.apk"), nil
	}
	if strings.HasSuffix(cmd, "com.baiz.capture.AppCatalog") {
		if f.unavailable {
			return nil, errors.New("companion not yet updated")
		}
		return []byte(`baiz_apps=[{"package":"com.example.app","name":"示例购物"},{"package":"com.other.pkg","name":"Example Reader"},{"package":"com.foreign.hidden","name":"unlisted app"}]`), nil
	}
	return f.base.Run(ctx, binary, args...)
}
func TestApplicationNamesEnrichOnlyRegisteredDevicePackages(t *testing.T) {
	m, base, _, _ := setup(t)
	base.packages = "package:com.example.app\npackage:com.other.pkg\n"
	f := &catalogRunner{base: base}
	m.options.Runner = f
	apps, warning, err := m.ListApplications(context.Background(), base.serial)
	if err != nil || warning != "" || len(apps) != 2 || apps[0].Name != "示例购物" || apps[1].Name != "Example Reader" {
		t.Fatal(apps, warning, err)
	}
	f.unavailable = true
	apps, warning, err = m.ListApplications(context.Background(), base.serial)
	if err != nil || warning == "" || len(apps) != 2 || apps[0].Name != apps[0].Package {
		t.Fatal("fallback mislabeled packages", apps, warning, err)
	}
	if _, _, err = m.ListApplications(context.Background(), "emulator-9999"); errorStatus(err) != 403 {
		t.Fatal("unregistered name lookup accepted", err)
	}
}
