package platform

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntelFieldErrorsIdentifyFieldAndByteLimit(t *testing.T) {
	for _, tc := range []struct {
		in   IntelInput
		want string
	}{
		{IntelInput{Value: "sample"}, "type 字段不能为空"},
		{IntelInput{Type: "note", Value: " "}, "value 字段不能为空"},
		{IntelInput{Type: "note", Value: "sample", Method: strings.Repeat("测", 9) + "A"}, "method 字段为 28 字节，上限 16 字节"},
		{IntelInput{Type: "note", Value: "sample", Method: "UNKNOWN"}, "method 字段仅接受"},
	} {
		if err := validateIntel(&tc.in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("want %q, got %v", tc.want, err)
		}
	}
}

func TestTechnicalIntelMetadataCRUDAndScope(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	other := testProject(t, s)
	h := testHandler(t, s)
	in := IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "web_service", Name: "边缘网关", Value: "nginx", Version: "1.24.0", Asset: "https://api.baiz.test", Method: "get", Notes: "反向代理与 TLS 终止", Source: "响应头 Server"}
	body, _ := json.Marshal(in)
	r := call(h, "POST", "/api/intelligence", string(body))
	if r.Code != 201 {
		t.Fatal(r.Code, r.Body)
	}
	var item Intelligence
	json.Unmarshal(r.Body.Bytes(), &item)
	if item.Version != in.Version || item.Name != in.Name || item.Method != "GET" || item.ScopeStatus != "in_scope" || item.Masked {
		t.Fatal(item)
	}
	in.Version = "1.25.0"
	body, _ = json.Marshal(in)
	r = call(h, "PUT", "/api/intelligence/"+item.ID, string(body))
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	var updated Intelligence
	json.Unmarshal(r.Body.Bytes(), &updated)
	if updated.CreatedAt != item.CreatedAt || updated.Version != "1.25.0" {
		t.Fatal(updated)
	}
	in.ProjectID = other.ID
	body, _ = json.Marshal(in)
	if r = call(h, "PUT", "/api/intelligence/"+item.ID, string(body)); r.Code != 403 {
		t.Fatal("cross-project edit allowed", r.Code)
	}
	if r = call(h, "DELETE", "/api/intelligence/"+item.ID+"?project_id="+other.ID, `{}`); r.Code != 403 {
		t.Fatal("cross-project delete allowed", r.Code)
	}
	if r = call(h, "DELETE", "/api/intelligence/"+item.ID+"?project_id="+p.ID, `{}`); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	state, _ := s.State()
	if len(state.Intelligence) != 0 {
		t.Fatal("delete did not persist")
	}
}
func TestOriginalCredentialsEncryptedAtRestAndLegacyReadable(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	value := "qa-quote\"key\nsecond&line"
	item, e := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "credential", Name: "自有测试账号", Value: value, Source: "source " + value, Notes: "notes " + value})
	if e != nil {
		t.Fatal(e)
	}
	var body, sealed []byte
	s.db.QueryRow("SELECT body,ciphertext FROM intelligence WHERE id=?", item.ID).Scan(&body, &sealed)
	if bytes.Contains(body, []byte("qa-quote")) || bytes.Contains(body, []byte("自有测试账号")) || len(sealed) == 0 {
		t.Fatal("credential payload not encrypted")
	}
	state, e := s.State()
	if e != nil || state.Intelligence[0].Value != value || state.Intelligence[0].Masked || !state.Intelligence[0].Encrypted || state.Intelligence[0].Notes != "notes "+value {
		t.Fatal(state.Intelligence, e)
	}
	legacy := Intelligence{ID: "legacy-intel", ProjectID: p.ID, TaskID: task.ID, Type: "token", Value: "••••••••", Masked: true}
	raw, _ := json.Marshal(legacy)
	nonce := make([]byte, s.aead.NonceSize())
	rand.Read(nonce)
	encrypted := s.aead.Seal(nonce, nonce, []byte(value), []byte(legacy.ID+":"+p.ID+":"+task.ID))
	s.db.Exec("INSERT INTO intelligence(id,body,ciphertext) VALUES(?,?,?)", legacy.ID, raw, encrypted)
	root := s.Root
	s.Close()
	s, e = Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	state, e = s.State()
	if e != nil || len(state.Intelligence) != 2 {
		t.Fatal(e)
	}
	for _, v := range state.Intelligence {
		if v.Value != value || v.Masked || !v.Encrypted {
			t.Fatal("legacy credential did not round-trip", v.ID)
		}
	}
}

func TestSDKConnectionCredentialKeepsDetailedOriginalEncrypted(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "reverse")
	value := "postgresql://synthetic:qa-only-password@db.example.test/qa"
	details := &IntelDetails{DiscoveryLocation: "sample-sha256/assets/sdk.json", DiscoveryMethod: "read authorized APK config", Evidence: "SDK initializer at Config.java:42", Purpose: "SDK test datastore", ValueLevel: "unknown", Prerequisites: "tenant, expiry and validity unknown", NextValidation: "confirm intended use on controlled fixture only"}
	item, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "connection_string", Value: value, Details: details, Source: "synthetic APK fixture"})
	if err != nil {
		t.Fatal(err)
	}
	var raw, sealed []byte
	if err = s.db.QueryRow("SELECT body,ciphertext FROM intelligence WHERE id=?", item.ID).Scan(&raw, &sealed); err != nil {
		t.Fatal(err)
	}
	if len(sealed) == 0 || bytes.Contains(raw, []byte("qa-only-password")) || bytes.Contains(raw, []byte(details.DiscoveryLocation)) {
		t.Fatal("SDK credential or discovery payload stored in plaintext")
	}
	items, err := s.TaskIntelligence(p.ID, task.ID)
	if err != nil || len(items) != 1 || items[0].Value != value || items[0].Details == nil || items[0].Details.Prerequisites != details.Prerequisites || items[0].Masked {
		t.Fatal("original SDK intelligence did not round trip", items, err)
	}
}
func TestIntelMCPPreservesVersionsAssetsAndLongOriginalValues(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	rt := NewRuntimeIntegration(s, "fake")
	rt.RegisterIntelRoutes(http.NewServeMux(), "127.0.0.1:39190")
	_, session := rt.issueIntelSession(p.ID, task.ID, "q", "run", newSecretSet())
	defer rt.revokeIntelSession(session)
	in := IntelInput{Type: "database", Name: "业务数据库", Value: "PostgreSQL", Version: "15.4", Asset: "db-a.internal:5432", Source: "合成配置"}
	first, e := rt.addIntelRecord(session, in)
	if e != nil {
		t.Fatal(e)
	}
	if first["duplicate"].(bool) {
		t.Fatal("first row duplicate")
	}
	duplicate, e := rt.addIntelRecord(session, in)
	if e != nil || !duplicate["duplicate"].(bool) {
		t.Fatal(e)
	}
	in.Version = "16.1"
	rt.addIntelRecord(session, in)
	in.Asset = "db-b.internal:5432"
	rt.addIntelRecord(session, in)
	original := strings.Repeat("original-", 600) + "\ncomplete"
	rt.addIntelRecord(session, IntelInput{Type: "secret", Value: original})
	listed, e := rt.listIntel(session, 100)
	if e != nil {
		t.Fatal(e)
	}
	items := listed["items"].([]map[string]any)
	if len(items) != 4 {
		t.Fatal("different versions or assets were merged", len(items))
	}
	if items[0]["value"] != original || items[0]["masked"] != false {
		t.Fatal("long value changed")
	}
}
func TestPreparationRejectsSkillParentSymlinkBeforeCleanup(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	spec, _, e := rt.prepare(task, "backend", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	outside := t.TempDir()
	os.Mkdir(filepath.Join(outside, "skills"), 0700)
	target := filepath.Join(outside, "skills", "keep.txt")
	os.WriteFile(target, []byte("untouched"), 0600)
	parent := filepath.Join(spec.Workspace, ".agents")
	os.RemoveAll(parent)
	os.Symlink(outside, parent)
	if _, _, e = rt.prepare(task, "backend", "", nil); e == nil {
		t.Fatal("symlink accepted")
	}
	raw, e := os.ReadFile(target)
	if e != nil || string(raw) != "untouched" {
		t.Fatal("cleanup escaped workspace", e)
	}
}
func TestOriginalAuthenticationValuesPreserveEscapedJSON(t *testing.T) {
	for _, htmlEscape := range []bool{false, true} {
		secret := "synthetic-\"runtime\nkey&value"
		set := newSecretSet()
		set.add("synthetic-", secret)
		var b bytes.Buffer
		encoder := json.NewEncoder(&b)
		encoder.SetEscapeHTML(htmlEscape)
		encoder.Encode(map[string]any{"token": secret, "nested": []string{secret}})
		masked := set.redact(b.String())
		var out map[string]any
		if e := json.Unmarshal([]byte(masked), &out); e != nil {
			t.Fatal(e)
		}
		if out["token"] != secret || masked != b.String() {
			t.Fatal("original authentication value changed", masked)
		}
	}
}
