package appstore

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestPartialDownloadDoesNotAcceptUnprovenCompletion(t *testing.T) {
	body := buildAPKBytes(t)
	for _, kind := range []string{"416 without length", "206 with unfinished range"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "416 without length" {
					w.WriteHeader(416)
					return
				}
				if r.Header.Get("Range") != "" {
					w.WriteHeader(503)
					return
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(body)-1, len(body)+100))
				w.WriteHeader(206)
				_, _ = w.Write(body)
			}))
			defer server.Close()
			source := NewWandoujia()
			source.AllowHost = func(string) bool { return true }
			source.RetryDelay = 0
			path := filepath.Join(t.TempDir(), "partial.apk.part")
			if kind == "416 without length" {
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := source.streamVerifiedAPK(context.Background(), StoreApp{DownloadURL: server.URL}, path); err == nil {
				t.Fatal("accepted incomplete or unproven APK")
			}
		})
	}
	for _, value := range []string{"bytes 0-99/50", "bytes 0-1/0", "bytes 0-1/nonsense"} {
		if _, err := contentRangeStart(value); err == nil {
			t.Fatal("accepted invalid total size", value)
		}
	}
}
