package platform

import (
	"baiz/internal/downloads"
	"context"
	"net/http"
	"net/url"
	"testing"
)

func TestDownloadSourcePersistsAndPinsOperations(t *testing.T) {
	t.Setenv("BAIZ_GITHUB_MIRROR", "")
	s := testStore(t)
	mux := http.NewServeMux()
	s.registerDownloadSource(mux)
	if r := call(mux, "GET", "/api/settings/download-source", ""); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	v, err := s.DownloadSourceSettings()
	if err != nil || v.Mode != downloads.Mirror {
		t.Fatal(v, err)
	}
	for _, body := range []string{`{}`, `{"mode":"arbitrary"}`, `{"mode":"https://proxy.test"}`} {
		if r := call(mux, "PUT", "/api/settings/download-source", body); r.Code != 400 {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	if r := call(mux, "PUT", "/api/settings/download-source", `{"mode":"official"}`); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	rt := &RuntimeIntegration{store: s}
	ctx, err := rt.downloadContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetDownloadSource(downloads.Mirror); err != nil {
		t.Fatal(err)
	}
	p, ok := downloads.FromContext(ctx)
	if !ok || p.Mode != downloads.Official {
		t.Fatal(p)
	}
	same, err := rt.downloadContext(ctx)
	if err != nil || same != ctx {
		t.Fatal("operation lost its pinned policy", err)
	}
	root := s.Root
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	v, err = reopened.DownloadSourceSettings()
	if err != nil || v.Mode != downloads.Mirror || v.UpdatedAt == "" {
		t.Fatal(v, err)
	}
}

func TestDownloadSourcePreservesLegacyPreferenceUntilSaved(t *testing.T) {
	t.Setenv("BAIZ_GITHUB_MIRROR", "off")
	s := testStore(t)
	v, err := s.DownloadSourceSettings()
	if err != nil || v.Mode != downloads.Official {
		t.Fatal(v, err)
	}
	if _, err = s.SetDownloadSource(downloads.Mirror); err != nil {
		t.Fatal(err)
	}
	v, err = s.DownloadSourceSettings()
	if err != nil || v.Mode != downloads.Mirror {
		t.Fatal(v, err)
	}
}

func TestOfficialSelectionOverridesLegacyGithubMirror(t *testing.T) {
	t.Setenv("BAIZ_GITHUB_MIRROR", "https://fixture-mirror.test/")
	origin := "https://github.com/test/tool/releases/download/v1/tool.zip"
	ctx := downloads.WithPolicy(context.Background(), downloads.Policy{Mode: downloads.Official})
	sources := githubSourcesContext(ctx, origin, "")
	if len(sources) != 1 || sources[0].URL != origin {
		t.Fatal(sources)
	}
	u, _ := url.Parse("https://fixture-mirror.test/" + origin)
	if allowedDownloadURLContext(ctx, u) {
		t.Fatal("official mode still allows mirror redirects")
	}
	ctx = downloads.WithPolicy(ctx, downloads.Policy{Mode: downloads.Mirror})
	if !allowedDownloadURLContext(ctx, u) || len(githubSourcesContext(ctx, origin, "")) != 2 {
		t.Fatal("mirror selection ignored")
	}
	t.Setenv("BAIZ_GITHUB_MIRROR", "off")
	if len(githubSourcesContext(ctx, origin, "")) < 2 {
		t.Fatal("saved mirror selection did not override legacy off")
	}
}
