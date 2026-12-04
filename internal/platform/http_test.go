package platform

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testHandler(t *testing.T, s *Store) http.Handler {
	t.Helper()
	h, e := NewHandler(s, t.TempDir(), "127.0.0.1:39190")
	if e != nil {
		t.Fatal(e)
	}
	return h
}
func call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:39190"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestHTTPActualRoutesAndEmptyLists(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	for _, path := range []string{"/healthz", "/api/state"} {
		w := call(h, "GET", path, "")
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	state := call(h, "GET", "/api/state", "")
	var decoded map[string]any
	if e := json.Unmarshal(state.Body.Bytes(), &decoded); e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"projects", "tasks", "intelligence", "knowledge", "samples", "devices", "activity"} {
		if array, ok := decoded[key].([]any); !ok || len(array) != 0 {
			t.Fatalf("%s is not an empty array: %v", key, decoded[key])
		}
	}
	if w := call(h, "POST", "/api/projects", `{"name":"missing device","scope":[]}`); w.Code != 400 {
		t.Fatal("missing project device accepted", w.Code)
	}
	s.transaction(func(tx *sql.Tx) error {
		return save(tx, "device", "android:emulator-test", map[string]any{"serial": "emulator-test", "platform": "android", "registered": true})
	})
	if w := call(h, "POST", "/api/projects", `{"name":"test","scope":["https://api.baiz.test"],"device_serial":"emulator-test"}`); w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(h, "GET", "/api/no-such-route", ""); w.Code != 404 || !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
		t.Fatal("unknown API is not JSON 404")
	}
	if w := call(h, "POST", "/anything", `{}`); w.Code != 405 {
		t.Fatal("POST static permitted", w.Code)
	}
}
func TestHTTPHostOriginAndBodyGuards(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	for _, tt := range []struct {
		name, host, origin, site string
		status                   int
	}{
		{"own", "127.0.0.1:39190", "", "", 200},
		{"vite", "127.0.0.1:39191", "http://127.0.0.1:39191", "same-origin", 200},
		{"localhost", "localhost:39190", "http://localhost:39190", "", 200},
		{"evilhost", "evil.example:39190", "", "", 403},
		{"evil-origin", "127.0.0.1:39190", "https://evil.example", "", 403},
		{"foreign-port", "127.0.0.1:39190", "http://127.0.0.1:1234", "", 403},
		{"null-origin", "127.0.0.1:39190", "null", "", 403},
		{"path-origin", "127.0.0.1:39190", "http://127.0.0.1:39190/path", "", 403},
		{"fetch-site", "127.0.0.1:39190", "", "cross-site", 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://127.0.0.1:39190/api/state", nil)
			r.Host = tt.host
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			if tt.site != "" {
				r.Header.Set("Sec-Fetch-Site", tt.site)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.status {
				t.Fatal(w.Code, w.Body)
			}
		})
	}
	for _, addr := range []string{"0.0.0.0:39190", "192.0.2.1:39190", ":39190", "localhost:0"} {
		if _, e := NewHandler(s, ".", addr); e == nil {
			t.Fatal("nonlocal/invalid bind accepted", addr)
		}
	}
	for _, body := range []string{`{"unknown":true}`, `{} {}`, `not-json`, strings.Repeat("x", (1<<20)+1)} {
		if w := call(h, "POST", "/api/projects", body); w.Code != 400 {
			t.Fatal("invalid body accepted", w.Code)
		}
	}
	r := httptest.NewRequest("POST", "http://127.0.0.1:39190/api/projects", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatal("CSRF-prone content type accepted")
	}
}
func multipartBody(t *testing.T, name string, body []byte, projectIDs ...string) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	writer := multipart.NewWriter(&b)
	if len(projectIDs) > 0 {
		writer.WriteField("project_id", projectIDs[0])
	}
	part, e := writer.CreateFormFile("file", name)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = part.Write(body); e != nil {
		t.Fatal(e)
	}
	writer.Close()
	return b.Bytes(), writer.FormDataContentType()
}
func TestHTTPUploadAndSampleReference(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	p := testProject(t, s)
	data := []byte("synthetic-package-bytes-not-an-executable")
	body, typ := multipartBody(t, "../../escape.apk", data, p.ID)
	r := httptest.NewRequest("POST", "http://127.0.0.1:39190/api/samples", bytes.NewReader(body))
	r.Header.Set("Content-Type", typ)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	var sample Sample
	if e := json.Unmarshal(w.Body.Bytes(), &sample); e != nil {
		t.Fatal(e)
	}
	if sample.Name != "escape.apk" || sample.Size != int64(len(data)) || len(sample.SHA256) != 64 || sample.Platform != "android" {
		t.Fatal("bad metadata", sample)
	}
	disk, e := os.ReadFile(filepath.Join(s.Root, "samples", sample.ID+".blob"))
	if e != nil || !bytes.Equal(disk, data) {
		t.Fatal("upload content lost", e)
	}
	if _, e = s.CreateTask(p.ID, "逆向", "reverse", "sample:"+sample.ID, "证据闭环"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.CreateTask(p.ID, "逆向", "reverse", "sample:missing", "证据闭环"); e == nil {
		t.Fatal("missing sample accepted")
	}
	if _, e = s.CreateTask(p.ID, "后端", "backend", "sample:"+sample.ID, "证据闭环"); e == nil {
		t.Fatal("backend accepted sample entry")
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }
func TestHTTPUploadBeyondOldLimitStreamsToDisk(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	header := "--baiz-boundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"too-big.apk\"\r\nContent-Type: application/octet-stream\r\n\r\n"
	body := io.MultiReader(strings.NewReader(header), io.LimitReader(zeroReader{}, (33<<20)+1), strings.NewReader("\r\n--baiz-boundary--\r\n"))
	r := httptest.NewRequest("POST", "http://127.0.0.1:39190/api/samples", body)
	r.Header.Set("Content-Type", "multipart/form-data; boundary=baiz-boundary")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatal("large upload rejected", w.Code, w.Body)
	}
	var sample Sample
	if err := json.Unmarshal(w.Body.Bytes(), &sample); err != nil {
		t.Fatal(err)
	}
	if sample.Size != (33<<20)+1 {
		t.Fatal("large upload truncated", sample.Size)
	}
	file, err := os.Open(filepath.Join(s.Root, "samples", sample.ID+".blob"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	hash := sha256.New()
	count, err := io.Copy(hash, file)
	if err != nil || count != sample.Size || hex.EncodeToString(hash.Sum(nil)) != sample.SHA256 {
		t.Fatal("stream integrity mismatch", count, err)
	}
	entries, err := os.ReadDir(filepath.Join(s.Root, "samples"))
	if err != nil || len(entries) != 1 {
		t.Fatal("unexpected partial files", err)
	}

}
func TestHTTPReportAvailabilityAndSPAFallback(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	webDir := t.TempDir()
	if e := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<main>Baiz SPA</main>"), 0600); e != nil {
		t.Fatal(e)
	}
	h, e := NewHandler(s, webDir, "127.0.0.1:39190")
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/tasks/" + task.ID + "/report"
	if w := call(h, "GET", path, ""); w.Code != 409 {
		t.Fatal("unfinished report downloadable", w.Code)
	}
	if w := call(h, "GET", "/tasks/123", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Baiz SPA") {
		t.Fatal("SPA fallback broken", w.Code, w.Body)
	}
	if w := call(h, "GET", "/assets/missing.js", ""); w.Code != 404 {
		t.Fatal("missing asset masquerades as SPA", w.Code)
	}
	if _, e = s.Action(task.ID, "start"); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 5; i++ {
		if e = s.Advance(); e != nil {
			t.Fatal(e)
		}
	}
	w := call(h, "GET", path, "")
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/markdown") || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("bad report download", w.Code, w.Header())
	}
}

func TestHTTPInterruptedSampleDoesNotPublishPartialFile(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	body := "--baiz-boundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"partial.apk\"\r\n\r\npartial"
	r := httptest.NewRequest("POST", "http://127.0.0.1:39190/api/samples", strings.NewReader(body))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=baiz-boundary")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatal("incomplete upload accepted", w.Code, w.Body)
	}
	state, err := s.State()
	if err != nil || len(state.Samples) != 0 {
		t.Fatal("partial sample published", err)
	}
	files, err := os.ReadDir(filepath.Join(s.Root, "samples"))
	if err != nil || len(files) != 0 {
		t.Fatal("partial staging file retained", err)
	}
}

func TestLargeSampleTransferHasNoShortJSONDeadline(t *testing.T) {
	s := testStore(t)
	server := httptest.NewUnstartedServer(testHandler(t, s))
	server.Config.ReadTimeout = 100 * time.Millisecond
	server.Config.WriteTimeout = 100 * time.Millisecond
	server.Start()
	defer server.Close()
	input, output := io.Pipe()
	go func() {
		defer output.Close()
		io.WriteString(output, "--baiz-boundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"slow.apk\"\r\n\r\n")
		time.Sleep(250 * time.Millisecond)
		io.WriteString(output, "synthetic\r\n--baiz-boundary--\r\n")
	}()
	request, err := http.NewRequest("POST", server.URL+"/api/samples", input)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "127.0.0.1:39190"
	request.Header.Set("Content-Type", "multipart/form-data; boundary=baiz-boundary")
	client := http.Client{Timeout: 3 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 201 {
		t.Fatal("upload inherited short JSON deadline", response.StatusCode)
	}
}
