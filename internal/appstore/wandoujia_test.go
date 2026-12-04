package appstore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	testPackage = "com.test.app"
	testID      = "12345"
	testName    = "测试应用"
	testVCode   = "99"
)

func buildAPKBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	file, err := archive.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatalf("create manifest entry: %v", err)
	}
	if _, err := file.Write([]byte("fake-manifest-bytes")); err != nil {
		t.Fatalf("write manifest entry: %v", err)
	}
	if err := archive.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

// newTestSource 起一套假豌豆荚（详情页 301 → /download 302）与假 CDN。
func newTestSource(t *testing.T, apk []byte, declaredMD5 string) (*WandoujiaSource, *httptest.Server) {
	t.Helper()
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		_, _ = w.Write(apk)
	}))
	store := httptest.NewServer(http.NewServeMux())
	mux := store.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("GET /apps/"+testPackage, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/apps/"+testID)
		w.WriteHeader(http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /apps/"+testID+"/download", func(w http.ResponseWriter, _ *http.Request) {
		location := fmt.Sprintf("%s/pkg/file.apk?pkg=%s&vcode=%s&fname=%s&md5=%s",
			cdn.URL, testPackage, testVCode, url.QueryEscape(testName), declaredMD5)
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("GET /apps/missing/download", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	t.Cleanup(store.Close)
	t.Cleanup(cdn.Close)

	source := NewWandoujia()
	source.Base = store.URL
	source.StoreAllowHost = func(host string) bool { return host == "127.0.0.1" }
	source.RetryDelay = 0
	source.AllowHost = func(host string) bool { return host == cdnURLHost(cdn.URL) }
	return source, cdn
}

func cdnURLHost(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return parsed.Hostname()
}

func TestLookupByPackageName(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	source, _ := newTestSource(t, apk, hex.EncodeToString(sum[:]))

	entry, err := source.Lookup(context.Background(), testPackage)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if entry.Package != testPackage || entry.VersionCode != testVCode || entry.Name != testName {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if entry.MD5 != hex.EncodeToString(sum[:]) {
		t.Fatalf("md5 mismatch: %s", entry.MD5)
	}
	if entry.DownloadURL == "" {
		t.Fatal("DownloadURL empty")
	}
}

func TestLookupByNumericIDAndURL(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	source, _ := newTestSource(t, apk, hex.EncodeToString(sum[:]))

	for _, ref := range []string{testID, source.Base + "/apps/" + testID} {
		entry, err := source.Lookup(context.Background(), ref)
		if err != nil {
			t.Fatalf("Lookup(%q): %v", ref, err)
		}
		if entry.Package != testPackage || entry.VersionCode != testVCode {
			t.Fatalf("Lookup(%q) unexpected entry: %+v", ref, entry)
		}
	}
}

func TestLookupMissingApp(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	source, _ := newTestSource(t, apk, hex.EncodeToString(sum[:]))

	if _, err := source.Lookup(context.Background(), "missing"); err == nil {
		t.Fatal("expected error for missing app")
	}
}

func TestLookupRejectsDisallowedCDN(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	source, _ := newTestSource(t, apk, hex.EncodeToString(sum[:]))
	source.AllowHost = WandoujiaHostAllowed // 默认白名单不含 127.0.0.1

	if _, err := source.Lookup(context.Background(), testPackage); err == nil {
		t.Fatal("expected host allowlist rejection")
	}
}

func TestDownloadWritesVerifiedAPK(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	source, _ := newTestSource(t, apk, hex.EncodeToString(sum[:]))
	dest := t.TempDir()

	result, err := source.Download(context.Background(), testPackage, dest)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	expected := filepath.Join(dest, testPackage+"-"+testVCode+".apk")
	if result.Path != expected {
		t.Fatalf("path = %q, want %q", result.Path, expected)
	}
	content, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read downloaded apk: %v", err)
	}
	if !bytes.Equal(content, apk) {
		t.Fatal("downloaded content differs from CDN payload")
	}
	if result.Size != int64(len(apk)) {
		t.Fatalf("size = %d, want %d", result.Size, len(apk))
	}
	if result.MD5 != hex.EncodeToString(sum[:]) {
		t.Fatalf("result md5 = %q", result.MD5)
	}
	sha := sha256.Sum256(apk)
	if result.SHA256 != hex.EncodeToString(sha[:]) {
		t.Fatalf("result sha256 = %q", result.SHA256)
	}
	if _, err := os.Stat(result.Path + ".part"); !os.IsNotExist(err) {
		t.Fatal("temporary .part file should be gone")
	}
}

func TestDownloadRejectsMD5Mismatch(t *testing.T) {
	apk := buildAPKBytes(t)
	source, _ := newTestSource(t, apk, "00000000000000000000000000000000")
	dest := t.TempDir()

	if _, err := source.Download(context.Background(), testPackage, dest); err == nil {
		t.Fatal("expected MD5 mismatch rejection")
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		t.Fatalf("read dest: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("rejected download left %d files behind", len(entries))
	}
}

// TestDownloadResumesAfterConnectionDrop：CDN 发送一半后断流，
// 续传请求带 Range 且只补剩余字节，最终 MD5/内容完整。
func TestDownloadResumesAfterConnectionDrop(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	cut := len(apk) / 2
	var served string
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if served == "" {
			served = "first"
			w.Header().Set("Content-Length", strconv.Itoa(len(apk)))
			_, _ = w.Write(apk[:cut])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			panic(http.ErrAbortHandler) // 掐断连接，模拟 CDN 半途掉线
		}
		served = "resumed"
		rangeHeader := r.Header.Get("Range")
		if rangeHeader != "bytes="+strconv.Itoa(cut)+"-" {
			t.Errorf("unexpected Range header %q", rangeHeader)
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", cut, len(apk)-1, len(apk)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(apk[cut:])
	}))
	defer cdn.Close()

	store := httptest.NewServer(http.NewServeMux())
	mux := store.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("GET /apps/"+testPackage, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/apps/"+testID)
		w.WriteHeader(http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /apps/"+testID+"/download", func(w http.ResponseWriter, _ *http.Request) {
		location := fmt.Sprintf("%s/file.apk?pkg=%s&vcode=%s&fname=%s&md5=%s",
			cdn.URL, testPackage, testVCode, url.QueryEscape(testName), hex.EncodeToString(sum[:]))
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	})
	defer store.Close()

	source := NewWandoujia()
	source.Base = store.URL
	source.StoreAllowHost = func(host string) bool { return host == "127.0.0.1" }
	source.RetryDelay = 0
	source.AllowHost = func(host string) bool { return host == cdnURLHost(cdn.URL) }
	dest := t.TempDir()

	result, err := source.Download(context.Background(), testPackage, dest)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if served != "resumed" {
		t.Fatal("CDN was never asked to resume")
	}
	content, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read apk: %v", err)
	}
	if !bytes.Equal(content, apk) {
		t.Fatal("resumed content differs from original")
	}
}

// TestDownloadKeepsPartialAcrossCalls：进程内重试耗尽后保留半成品，
// 新的下载调用（模拟任务重试/服务重启）从既有偏移 Range 续传直至完成。
func TestDownloadKeepsPartialAcrossCalls(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	cut := len(apk) / 2
	var mu sync.Mutex
	mode := "abort"
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		current := mode
		mu.Unlock()
		if current == "abort" {
			w.Header().Set("Content-Length", strconv.Itoa(len(apk)))
			_, _ = w.Write(apk[:cut])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			panic(http.ErrAbortHandler)
		}
		if r.Header.Get("Range") != "bytes="+strconv.Itoa(cut)+"-" {
			t.Errorf("resume call sent Range %q, want bytes=%d-", r.Header.Get("Range"), cut)
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", cut, len(apk)-1, len(apk)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(apk[cut:])
	}))
	defer cdn.Close()

	source := newSourceForCDN(t, cdn, hex.EncodeToString(sum[:]))
	dest := t.TempDir()

	if _, err := source.Download(context.Background(), testPackage, dest); err == nil {
		t.Fatal("expected download to fail while CDN keeps dropping")
	}
	parts, err := filepath.Glob(filepath.Join(dest, "*.part"))
	if err != nil || len(parts) != 1 {
		t.Fatalf("expected exactly one kept .part file, got %d (err=%v)", len(parts), err)
	}
	info, err := os.Stat(parts[0])
	if err != nil {
		t.Fatalf("stat part: %v", err)
	}
	if info.Size() != int64(cut) {
		t.Fatalf("part size = %d, want %d", info.Size(), cut)
	}

	mu.Lock()
	mode = "resume"
	mu.Unlock()
	result, err := source.Download(context.Background(), testPackage, dest)
	if err != nil {
		t.Fatalf("resume download: %v", err)
	}
	content, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read resumed apk: %v", err)
	}
	if !bytes.Equal(content, apk) {
		t.Fatal("resumed content differs from original")
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		t.Fatalf("read dest: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("completed download left %d files, want only the final apk", len(entries))
	}
}

// TestDownloadCompletesWhenPartAlreadyComplete：上次在 EOF 前一刻断开，
// 半成品已覆盖整个文件，CDN 对 Range 回 416，客户端应直接进入完整性校验并成功。
func TestDownloadCompletesWhenPartAlreadyComplete(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	requests := 0
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			// 声明比实际多 1 字节，写完全部内容后掐断，客户端必然收到流错误。
			w.Header().Set("Content-Length", strconv.Itoa(len(apk)+1))
			_, _ = w.Write(apk)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			panic(http.ErrAbortHandler)
		}
		if r.Header.Get("Range") != "bytes="+strconv.Itoa(len(apk))+"-" {
			t.Errorf("unexpected Range %q", r.Header.Get("Range"))
		}
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer cdn.Close()

	source := newSourceForCDN(t, cdn, hex.EncodeToString(sum[:]))
	dest := t.TempDir()

	result, err := source.Download(context.Background(), testPackage, dest)
	if err != nil {
		t.Fatalf("download should complete via 416 finalization: %v", err)
	}
	content, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read apk: %v", err)
	}
	if !bytes.Equal(content, apk) {
		t.Fatal("finalized content differs from original")
	}
}

// newSourceForCDN 起假豌豆荚商店，/download 302 到指定 CDN，MD5 用直链参数声明。
func newSourceForCDN(t *testing.T, cdn *httptest.Server, declaredMD5 string) *WandoujiaSource {
	t.Helper()
	store := httptest.NewServer(http.NewServeMux())
	mux := store.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("GET /apps/"+testPackage, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/apps/"+testID)
		w.WriteHeader(http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /apps/"+testID+"/download", func(w http.ResponseWriter, _ *http.Request) {
		location := fmt.Sprintf("%s/pkg/file.apk?pkg=%s&vcode=%s&fname=%s&md5=%s",
			cdn.URL, testPackage, testVCode, url.QueryEscape(testName), declaredMD5)
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	})
	t.Cleanup(store.Close)

	source := NewWandoujia()
	source.Base = store.URL
	source.StoreAllowHost = func(host string) bool { return host == "127.0.0.1" }
	source.RetryDelay = 0
	source.AllowHost = func(host string) bool { return host == cdnURLHost(cdn.URL) }
	return source
}

func TestContentRangeStart(t *testing.T) {
	for _, test := range []struct {
		value string
		want  int64
		ok    bool
	}{
		{"bytes 42-99/100", 42, true},
		{"", 0, false},
		{"bytes 99-42/100", 0, false},
		{"items 0-1/2", 0, false},
	} {
		got, err := contentRangeStart(test.value)
		if test.ok && (err != nil || got != test.want) {
			t.Fatalf("contentRangeStart(%q) = %d, %v", test.value, got, err)
		}
		if !test.ok && err == nil {
			t.Fatalf("contentRangeStart(%q) unexpectedly succeeded", test.value)
		}
	}
}

func TestDownloadRejectsRelativeDestination(t *testing.T) {
	apk := buildAPKBytes(t)
	sum := md5.Sum(apk)
	source, _ := newTestSource(t, apk, hex.EncodeToString(sum[:]))

	if _, err := source.Download(context.Background(), testPackage, "relative/dir"); err == nil {
		t.Fatal("expected relative destination rejection")
	}
}

func TestWandoujiaHostAllowed(t *testing.T) {
	allowed := []string{"wandoujia.com", "www.wandoujia.com", "25pp.com", "ucdl.25pp.com"}
	denied := []string{"evil.com", "wandoujia.com.evil.com", "25pp.com.evil.com", ""}
	for _, host := range allowed {
		if !WandoujiaHostAllowed(host) {
			t.Fatalf("%q should be allowed", host)
		}
	}
	for _, host := range denied {
		if WandoujiaHostAllowed(host) {
			t.Fatalf("%q should be denied", host)
		}
	}
}

func TestIsPackageName(t *testing.T) {
	valid := []string{"com.tencent.mm", "a.b", "com.example.app_2"}
	invalid := []string{"", "com..example", ".com.example", "com.example.", "com.exa mple", "com/evil"}
	for _, ref := range valid {
		if !isPackageName(ref) {
			t.Fatalf("%q should be a valid package name", ref)
		}
	}
	for _, ref := range invalid {
		if isPackageName(ref) {
			t.Fatalf("%q should be rejected", ref)
		}
	}
}

const searchPageFixture = `<ul id="j-search-list" class="app-box clearfix">
<li class="search-item search-searchitems">
    <div class="app-desc">
        <h2 class="app-title-h2"><a href="https://www.wandoujia.com/apps/596157" class="name">微信</a></h2>
        <div class="meta"><span>2.3亿人安装</span></div>
    </div>
  <a data-app-id="596157" data-app-name="微信" data-app-pname="com.tencent.mm" data-app-vcode="3180" data-app-vname="8.0.78" data-app-icon="https://android-artworks.25pp.com/icon.png"
    class="detail-check-btn"
    href="https://www.wandoujia.com/apps/596157">查看</a>
</li>
<li class="search-item search-searchitems">
  <a data-app-id="280155" data-app-name="MOMO陌陌" data-app-pname="com.immomo.momo" data-app-vcode="15054" data-app-vname="9.22.8" data-app-icon="https://android-artworks.25pp.com/momo.png"
    class="detail-check-btn" href="x">查看</a>
</li>
<li class="search-item search-searchitems">
  <a class="detail-check-btn" href="x">缺少属性</a>
</li>
</ul>`

func TestParseSearchResults(t *testing.T) {
	results := parseSearchResults(searchPageFixture)
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	first := results[0]
	if first.AppID != "596157" || first.Package != "com.tencent.mm" || first.Name != "微信" ||
		first.VersionCode != "3180" || first.VersionName != "8.0.78" {
		t.Fatalf("unexpected first result: %+v", first)
	}
	if first.Installs != "2.3亿人安装" {
		t.Fatalf("installs = %q", first.Installs)
	}
	if first.DetailURL != WandoujiaDefaultBase+"/apps/596157" {
		t.Fatalf("detail url = %q", first.DetailURL)
	}
	if results[1].Installs != "" {
		t.Fatalf("second installs = %q, want empty", results[1].Installs)
	}
}

func TestSearchEndToEnd(t *testing.T) {
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			w.Header().Set("Location", "/search/14969806060801622287")
			w.WriteHeader(http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(searchPageFixture))
	}))
	defer store.Close()

	source := NewWandoujia()
	source.Base = store.URL
	source.StoreAllowHost = func(host string) bool { return host == "127.0.0.1" }
	source.RetryDelay = 0
	results, err := source.Search(context.Background(), "微信")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
}

func TestSearchRetriesLowercasedQuery(t *testing.T) {
	var seenKeys []string
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			key := r.URL.Query().Get("key")
			seenKeys = append(seenKeys, key)
			if key == "WeChat" {
				_, _ = w.Write([]byte("<ul>没有结果</ul>"))
				return
			}
			_, _ = w.Write([]byte(searchPageFixture))
			return
		}
		_, _ = w.Write([]byte(searchPageFixture))
	}))
	defer store.Close()

	source := NewWandoujia()
	source.Base = store.URL
	source.StoreAllowHost = func(host string) bool { return host == "127.0.0.1" }
	source.RetryDelay = 0
	results, err := source.Search(context.Background(), "WeChat")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	if len(seenKeys) != 2 || seenKeys[0] != "WeChat" || seenKeys[1] != "wechat" {
		t.Fatalf("should retry once with lowercase, saw %v", seenKeys)
	}
}

func TestWandoujiaIconHostAllowed(t *testing.T) {
	allowed := []string{"android-artworks.25pp.com", "25pp.com", "img.ucdl.pp.uc.cn", "pp.uc.cn"}
	denied := []string{"evil.com", "25pp.com.evil.com", "pp.uc.cn.evil.com", ""}
	for _, host := range allowed {
		if !WandoujiaIconHostAllowed(host) {
			t.Fatalf("%q should be allowed", host)
		}
	}
	for _, host := range denied {
		if WandoujiaIconHostAllowed(host) {
			t.Fatalf("%q should be denied", host)
		}
	}
}

func TestFetchIconRejectsForeignHost(t *testing.T) {
	source := NewWandoujia()
	if _, _, err := source.FetchIcon(context.Background(), "https://evil.com/icon.png"); err == nil {
		t.Fatal("expected foreign icon host rejection")
	}
}

func TestFetchIconRejectsRedirectToForeignHost(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png"))
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/icon.png", http.StatusFound)
	}))
	defer redirect.Close()

	source := NewWandoujia()
	source.IconAllowHost = func(host string) bool { return host == "localhost" }
	allowedURL := strings.Replace(redirect.URL, "127.0.0.1", "localhost", 1)
	if _, _, err := source.FetchIcon(context.Background(), allowedURL+"/icon.png"); err == nil || !strings.Contains(err.Error(), "非白名单") {
		t.Fatalf("expected redirected foreign host rejection, got %v", err)
	}
}

func TestFetchIconRejectsOversizeBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(bytes.Repeat([]byte{'x'}, (4<<20)+1))
	}))
	defer server.Close()
	source := NewWandoujia()
	source.IconAllowHost = func(host string) bool { return host == "127.0.0.1" }
	if _, _, err := source.FetchIcon(context.Background(), server.URL+"/icon.png"); err == nil || !strings.Contains(err.Error(), "4MB") {
		t.Fatalf("expected oversize icon rejection, got %v", err)
	}
}
