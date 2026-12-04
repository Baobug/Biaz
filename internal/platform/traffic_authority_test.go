package platform

import (
	"bytes"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"baiz/internal/traffic"
)

// replaceCA re-signs a stored CA with the given expiry so validation reads a signed NotAfter.
func replaceCA(t *testing.T, s *Store, kind, key string, a *traffic.Authority, notAfter time.Time) *traffic.Authority {
	t.Helper()
	template := *a.Certificate
	template.NotBefore, template.NotAfter = notAfter.Add(-24*time.Hour), notAfter
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &a.Key.PublicKey, a.Key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	signed := &traffic.Authority{Certificate: cert, Key: a.Key}
	if err := s.transaction(func(tx *sql.Tx) error {
		record, err := get[taskAuthorityRecord](tx, kind, key)
		if err != nil {
			return err
		}
		record.PEM, record.Fingerprint, record.ExpiresAt = signed.PEM(), signed.Fingerprint(), notAfter.UTC().Format(time.RFC3339)
		return save(tx, kind, record.ID, record)
	}); err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestExpiredDeviceCARenews(t *testing.T) {
	s := testStore(t)
	const serial = "emulator-5554"
	authority, err := s.deviceAuthority(serial)
	if err != nil {
		t.Fatal(err)
	}
	authority = replaceCA(t, s, "device_ca", deviceAuthorityID(serial), authority, time.Now().Add(-time.Hour))
	fresh, err := s.taskAuthority(Task{DeviceSerial: serial})
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.Validate(); err != nil || fresh.RenewalDue() || fresh.Fingerprint() == authority.Fingerprint() {
		t.Fatal("expired device CA was not renewed", err)
	}
	var record taskAuthorityRecord
	if err := s.transaction(func(tx *sql.Tx) error {
		var e error
		record, e = get[taskAuthorityRecord](tx, "device_ca", deviceAuthorityID(serial))
		return e
	}); err != nil {
		t.Fatal(err)
	}
	end, err := time.Parse(time.RFC3339, record.ExpiresAt)
	if err != nil || record.Fingerprint != fresh.Fingerprint() || time.Until(end) < 6*24*time.Hour {
		t.Fatal("renewed CA was not stored", record.ExpiresAt, err)
	}
	again, err := s.taskAuthority(Task{DeviceSerial: serial})
	if err != nil || !bytes.Equal(fresh.PEM(), again.PEM()) {
		t.Fatal("renewed CA changed on next read", err)
	}
}

func TestExpiringCARenewsBeforeExpiry(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	before, err := s.taskAuthority(task)
	if err != nil {
		t.Fatal(err)
	}
	before = replaceCA(t, s, "traffic_ca", "traffic_ca:"+task.ID, before, time.Now().Add(time.Hour))
	after, err := s.taskAuthority(task)
	if err != nil || after.RenewalDue() || after.Fingerprint() == before.Fingerprint() {
		t.Fatal("expiring task CA was not renewed", err)
	}
	var record taskAuthorityRecord
	if err := s.transaction(func(tx *sql.Tx) error {
		var e error
		record, e = get[taskAuthorityRecord](tx, "traffic_ca", "traffic_ca:"+task.ID)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if record.ProjectID != p.ID || record.TaskID != task.ID || record.Fingerprint != after.Fingerprint() {
		t.Fatal("renewal lost the task scope", record)
	}

	const serial = "emulator-5554"
	device, err := s.deviceAuthority(serial)
	if err != nil {
		t.Fatal(err)
	}
	device = replaceCA(t, s, "device_ca", deviceAuthorityID(serial), device, time.Now().Add(time.Hour))
	renewed, err := s.deviceAuthority(serial)
	if err != nil || renewed.RenewalDue() || renewed.Fingerprint() == device.Fingerprint() {
		t.Fatal("expiring device CA was not renewed", err)
	}
	viaTask, err := s.taskAuthority(Task{ID: "other", ProjectID: p.ID, DeviceSerial: serial})
	if err != nil || !bytes.Equal(viaTask.PEM(), renewed.PEM()) {
		t.Fatal("task did not see the renewed device CA", err)
	}
}

func TestMismatchedCAKeyIsReportedNotRenewed(t *testing.T) {
	const serial = "emulator-5554"
	task := Task{ID: "test-task", ProjectID: "test-project"}
	device := Task{DeviceSerial: serial}
	other, err := traffic.NewAuthority("other")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, kind, key, owner string
		task                   Task
		untilExpiry            time.Duration
	}{
		{"expiring task", "traffic_ca", "traffic_ca:" + task.ID, task.ID, task, time.Hour},
		{"expired task", "traffic_ca", "traffic_ca:" + task.ID, task.ID, task, -time.Hour},
		{"expiring device", "device_ca", deviceAuthorityID(serial), serial, device, time.Hour},
		{"expired device", "device_ca", deviceAuthorityID(serial), serial, device, -time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			if _, err := s.taskAuthority(tc.task); err != nil {
				t.Fatal(err)
			}
			// Keep the sealed private key, but store a certificate signed by another key.
			replaceCA(t, s, tc.kind, tc.key, other, time.Now().Add(tc.untilExpiry))
			readBody := func() string {
				t.Helper()
				var body string
				if err := s.db.QueryRow("SELECT body FROM records WHERE kind=? AND id=?", tc.kind, tc.key).Scan(&body); err != nil {
					t.Fatal(err)
				}
				return body
			}
			before := readBody()
			_, err := s.taskAuthority(tc.task)
			if err == nil || !strings.Contains(err.Error(), tc.owner) || !strings.Contains(err.Error(), "CA 密钥不匹配") {
				t.Fatalf("expected key mismatch naming the CA owner, got %v", err)
			}
			if readBody() != before {
				t.Fatal("invalid authority was overwritten")
			}
		})
	}
}

func TestLegacyCAFailureShowsExpiredDeviceCA(t *testing.T) {
	s := testStore(t)
	const (
		serial        = "emulator-5554"
		beijingExpiry = "2001-05-02 03:23:45 北京时间"
		legacy        = "流量采集准备失败：任务 CA 缺失、无效或过期"
	)
	authority, err := s.deviceAuthority(serial)
	if err != nil {
		t.Fatal(err)
	}
	replaceCA(t, s, "device_ca", deviceAuthorityID(serial), authority, time.Date(2001, 5, 1, 19, 23, 45, 0, time.UTC))
	for _, task := range []Task{
		{ID: "login", DeviceSerial: serial, Login: &TaskLoginPreparation{Mode: "install", Status: "failed", Error: legacy}},
		{ID: "discovery", DeviceSerial: serial, Discovery: &APIDiscovery{Status: "failed", Error: legacy}},
	} {
		t.Run(task.ID, func(t *testing.T) {
			if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
				t.Fatal(err)
			}
			readTask := func() Task {
				t.Helper()
				saved, err := s.Task(task.ID)
				if err != nil {
					t.Fatal(err)
				}
				return saved
			}
			failure := func(saved Task) string {
				if saved.Login != nil {
					return saved.Login.Error
				}
				return saved.Discovery.Error
			}
			shown := readTask()
			s.presentTask(&shown)
			if message := failure(shown); !strings.Contains(message, legacy) || !strings.Contains(message, serial) || !strings.Contains(message, beijingExpiry) {
				t.Fatalf("expected legacy failure with current CA diagnostics, got %q", message)
			}
			if message := failure(readTask()); message != legacy {
				t.Fatalf("stored failure changed to %q", message)
			}
		})
	}
}

func TestTaskCAStableScopedAndPrivateKeySealed(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	first := testTask(t, s, p, "backend")
	other := testTask(t, s, p, "backend")
	a, e := s.taskAuthority(first)
	if e != nil {
		t.Fatal(e)
	}
	again, e := s.taskAuthority(first)
	if e != nil || !bytes.Equal(a.PEM(), again.PEM()) {
		t.Fatal("task CA changed on resume", e)
	}
	b, e := s.taskAuthority(other)
	if e != nil || bytes.Equal(a.PEM(), b.PEM()) {
		t.Fatal("other task reused CA", e)
	}
	private, _ := x509.MarshalPKCS8PrivateKey(a.Key)
	var raw []byte
	s.db.QueryRow("SELECT body FROM records WHERE kind='traffic_ca' AND id=?", "traffic_ca:"+first.ID).Scan(&raw)
	if bytes.Contains(raw, private) || bytes.Contains(raw, []byte("PRIVATE KEY")) {
		t.Fatal("private key not sealed")
	}
	encoded, _ := json.Marshal(a)
	if string(encoded) != "{}" {
		t.Fatal("authority can leak through JSON", string(encoded))
	}
	rt := NewRuntimeIntegration(s, "fake")
	mux := http.NewServeMux()
	rt.registerHTTPSRoutes(mux)
	request := httptest.NewRequest("GET", "/api/tasks/"+first.ID+"/https/ca", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, request)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), a.PEM()) || strings.Contains(w.Body.String(), "PRIVATE KEY") {
		t.Fatal("CA export invalid", w.Code)
	}
	if e = s.transaction(func(tx *sql.Tx) error {
		record, e := get[taskAuthorityRecord](tx, "traffic_ca", "traffic_ca:"+first.ID)
		if e != nil {
			return e
		}
		record.ProjectID = "wrong"
		return save(tx, "traffic_ca", record.ID, record)
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.taskAuthority(first); e == nil {
		t.Fatal("cross-project CA unsealed")
	}
}
func TestNewTaskHTTPSModeDefaultsAndExplicitCipher(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	saveProvider(t, s)
	for _, test := range []struct{ mode, want string }{{"", "auto"}, {"auto", "auto"}, {"opaque", "opaque"}} {
		task, e := s.CreateTaskWithOptions(p.ID, "HTTPS mode", "backend", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", AutoValidation: true, HTTPSMode: test.mode, Runtime: ExecutionSelection{ProviderID: "test"}})
		if e != nil || task.HTTPSMode != test.want {
			t.Fatal("wrong new task HTTPS policy", task.HTTPSMode, e)
		}
	}
	if _, e := s.CreateTaskWithOptions(p.ID, "invalid", "backend", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", HTTPSMode: "unknown", Runtime: ExecutionSelection{ProviderID: "test"}}); e == nil {
		t.Fatal("unknown HTTPS policy accepted")
	}
}
