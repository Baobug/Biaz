package appstore

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReferencesOnlyAcceptOfficialAppPages(t *testing.T) {
	for _, ref := range []string{"https://evil.test/apps/123", "https://wandoujia.com.evil.test/apps/123", "file://www.wandoujia.com/apps/123", "https://u@www.wandoujia.com/apps/123", "//www.wandoujia.com/apps/123", "https://www.wandoujia.com/apps/123/other", "https://www.wandoujia.com/apps/not-a-number", "../app", "+12"} {
		if ValidateRef(ref) == nil {
			t.Fatal("accepted unsafe ref", ref)
		}
	}
	for _, ref := range []string{"12345", "com.example.app", "https://www.wandoujia.com/apps/12345"} {
		if err := ValidateRef(ref); err != nil {
			t.Fatal(ref, err)
		}
	}
}
func TestSearchRedirectUsesCookiesAndRejectsForeignHop(t *testing.T) {
	t.Run("cookie", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/search" {
				http.SetCookie(w, &http.Cookie{Name: "search", Value: "yes", Path: "/"})
				http.Redirect(w, r, "/search/token", 302)
				return
			}
			if cookie, e := r.Cookie("search"); e != nil || cookie.Value != "yes" {
				t.Error("search redirect dropped cookie")
			}
			w.Write([]byte(searchPageFixture))
		}))
		defer server.Close()
		source := NewWandoujia()
		source.Base = server.URL
		source.StoreAllowHost = func(h string) bool { return h == "127.0.0.1" }
		rows, err := source.Search(context.Background(), "微信")
		if err != nil || len(rows) != 2 {
			t.Fatal(rows, err)
		}
	})
	t.Run("foreign", func(t *testing.T) {
		var contacted atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted.Add(1); w.Write([]byte(searchPageFixture)) }))
		defer target.Close()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, strings.Replace(target.URL, "127.0.0.1", "localhost", 1), 302)
		}))
		defer server.Close()
		source := NewWandoujia()
		source.Base = server.URL
		source.StoreAllowHost = func(h string) bool { return h == "127.0.0.1" }
		if _, err := source.Search(context.Background(), "test"); err == nil {
			t.Fatal("foreign search redirect accepted")
		}
		if contacted.Load() != 0 {
			t.Fatal("contacted foreign search host")
		}
	})
}
func TestLookupValidatesEveryMetadataURLAndFilename(t *testing.T) {
	for _, location := range []string{"file://127.0.0.1/file.apk?pkg=com.test.app&vcode=1", "http://u@127.0.0.1/file.apk?pkg=com.test.app&vcode=1", "http://127.0.0.1/file.apk?pkg=../escape&vcode=1", "http://127.0.0.1/file.apk?pkg=com.test.app&vcode=../../escape", "http://127.0.0.1/file.apk?pkg=com.test.app&vcode=1&md5=not-a-hash", "https://25pp.com.evil.test/a?pkg=com.test.app&vcode=1"} {
		t.Run(location, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Location", location); w.WriteHeader(302) }))
			defer server.Close()
			source := NewWandoujia()
			source.Base = server.URL
			source.StoreAllowHost = func(h string) bool { return h == "127.0.0.1" }
			source.AllowHost = func(h string) bool { return h == "127.0.0.1" }
			if _, err := source.Lookup(context.Background(), "123"); err == nil {
				t.Fatal("unsafe metadata accepted")
			}
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://evil.test/apps/123")
		w.WriteHeader(301)
	}))
	defer server.Close()
	source := NewWandoujia()
	source.Base = server.URL
	source.StoreAllowHost = func(h string) bool { return h == "127.0.0.1" }
	if _, err := source.Lookup(context.Background(), "com.test.app"); err == nil {
		t.Fatal("foreign package redirect accepted")
	}
}
func TestDownloadRedirectSizeAndAPKValidation(t *testing.T) {
	t.Run("redirect", func(t *testing.T) {
		var contacted atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted.Add(1) }))
		defer target.Close()
		redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, strings.Replace(target.URL, "127.0.0.1", "localhost", 1), 302)
		}))
		defer redirect.Close()
		source := NewWandoujia()
		source.AllowHost = func(h string) bool { return h == "127.0.0.1" }
		source.RetryDelay = 0
		destination := t.TempDir() + "/download.part"
		err := source.streamVerifiedAPK(context.Background(), StoreApp{DownloadURL: redirect.URL}, destination)
		if err == nil || contacted.Load() != 0 {
			t.Fatal("foreign download redirect reached", err, contacted.Load())
		}
	})
	for _, test := range []struct {
		name string
		data []byte
		max  int64
	}{{"oversize", buildAPKBytes(t), 16}, {"invalid zip", []byte("not-an-apk"), 1024}} {
		t.Run(test.name, func(t *testing.T) {
			sum := md5.Sum(test.data)
			source, _ := newTestSource(t, test.data, hex.EncodeToString(sum[:]))
			source.MaxAPKBytes = test.max
			dest := t.TempDir()
			if _, err := source.Download(context.Background(), testPackage, dest); err == nil {
				t.Fatal("invalid package accepted")
			}
			entries, err := os.ReadDir(dest)
			if err != nil || len(entries) != 0 {
				t.Fatal("failed download left files", entries, err)
			}
		})
	}
}
func TestIconRejectsMarkupAndSearchFiltersIconURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("<svg onload='alert(1)'></svg>"))
	}))
	defer server.Close()
	source := NewWandoujia()
	source.IconAllowHost = func(h string) bool { return h == "127.0.0.1" }
	if _, _, err := source.FetchIcon(context.Background(), server.URL); err == nil {
		t.Fatal("markup disguised as PNG accepted")
	}
	fixture := `<li class="search-item"><a class="detail-check-btn" data-app-id="123" data-app-pname="com.test.app" data-app-name="test" data-app-icon="https://evil.test/a.png"></a></li>`
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, fixture) }))
	defer store.Close()
	source.Base = store.URL
	source.StoreAllowHost = func(h string) bool { return h == "127.0.0.1" }
	results, err := source.Search(context.Background(), "test")
	if err != nil || len(results) != 1 || results[0].Icon != "" {
		t.Fatal("unsafe icon survived", results, err)
	}
	detail, _ := url.Parse(results[0].DetailURL)
	if detail.Scheme != "https" || detail.Hostname() != "www.wandoujia.com" {
		t.Fatal("detail link is not official HTTPS")
	}
}
