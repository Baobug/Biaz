package platform

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"baiz/internal/appstore"
	"baiz/internal/device"
)

type glueDeviceRunner struct{ calls atomic.Int32 }

func (r *glueDeviceRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	r.calls.Add(1)
	if strings.Join(args, " ") == "devices -l" {
		return []byte("List of devices attached\n"), nil
	}
	return nil, errors.New("unexpected synthetic device command")
}

type glueAppSource struct{ calls atomic.Int32 }

func (s *glueAppSource) Search(context.Context, string) ([]appstore.StoreSearchResult, error) {
	s.calls.Add(1)
	return []appstore.StoreSearchResult{{AppID: "123", Package: "test.baiz.synthetic", Name: "合成商店应用"}}, nil
}
func (s *glueAppSource) Lookup(context.Context, string) (appstore.StoreApp, error) {
	s.calls.Add(1)
	return appstore.StoreApp{}, errors.New("not used")
}
func (s *glueAppSource) FetchIcon(context.Context, string) ([]byte, string, error) {
	s.calls.Add(1)
	return nil, "", errors.New("not used")
}
func (s *glueAppSource) Download(context.Context, string, string) (appstore.StoreDownloadResult, error) {
	s.calls.Add(1)
	return appstore.StoreDownloadResult{}, errors.New("not used")
}

func TestIntegrationsAreExplicitAndGuardedBeforeToolAccess(t *testing.T) {
	store := testStore(t)
	runner, source := &glueDeviceRunner{}, &glueAppSource{}
	devices, err := NewDeviceIntegration(store, "fake-adb", "fake-emulator", device.Options{
		Runner: runner,
		Resolver: func(_, configured string) (string, error) {
			return configured, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { devices.Close() })
	market, err := NewAppStoreIntegration(store, source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { market.Close() })
	h, err := NewHandlerWithIntegrations(store, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: devices, AppStore: market})
	if err != nil {
		t.Fatal(err)
	}
	if runner.calls.Load() != 0 || source.calls.Load() != 0 {
		t.Fatal("constructors accessed tools or network")
	}
	for _, path := range []string{"/api/state", "/api/appstore/downloads"} {
		if response := call(h, "GET", path, ""); response.Code != http.StatusOK {
			t.Fatal(path, response.Code, response.Body)
		}
	}
	for _, path := range []string{"/api/devices", "/api/devices/emulator-5554/root", "/api/appstore/wandoujia/search?q=test", "/api/appstore/wandoujia/download"} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:39190"+path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://outside.example.test")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		if response.Code != http.StatusForbidden {
			t.Fatal("integration escaped shared Origin protection", path, response.Code)
		}
	}
	if runner.calls.Load() != 0 || source.calls.Load() != 0 {
		t.Fatal("background state reads or blocked requests triggered integrations")
	}
	project := testProject(t, store)
	if response := call(h, "GET", "/api/devices?project_id="+project.ID, ""); response.Code != http.StatusOK || runner.calls.Load() == 0 {
		t.Fatal("explicit device discovery was not routed", response.Code, response.Body)
	}
	if response := call(h, "GET", "/api/appstore/wandoujia/search?q=test", ""); response.Code != http.StatusOK || source.calls.Load() != 1 {
		t.Fatal("explicit store search was not routed", response.Code, response.Body)
	}
	before := runner.calls.Load()
	if err := store.transaction(func(tx *sql.Tx) error {
		return save(tx, "device", "android:synthetic", device.Device{Serial: "synthetic", Platform: "android", Registered: true, State: "offline", RootStatus: "unknown"})
	}); err != nil {
		t.Fatal(err)
	}
	state, err := store.State()
	if err != nil || len(state.Devices) != 1 || runner.calls.Load() != before {
		t.Fatal("device snapshot read must not access tools", err, len(state.Devices))
	}
}

func TestUnconfiguredIntegrationsReturnUnavailable(t *testing.T) {
	h := testHandler(t, testStore(t))
	for _, path := range []string{"/api/devices", "/api/devices/local-emulators", "/api/appstore/wandoujia/search?q=test"} {
		if response := call(h, "GET", path, ""); response.Code != http.StatusServiceUnavailable {
			t.Fatal(path, response.Code, response.Body)
		}
	}
}
