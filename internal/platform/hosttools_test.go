package platform

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPickAssetSkipsOversizedAndSelectsMatch(t *testing.T) {
	release := githubRelease{TagName: "v1.2.3", Assets: []githubAsset{
		{Name: "jadx-1.2.3.zip", Size: maxDownload + 1, URL: "https://api.github.com/oversized"},
		{Name: "jadx-gui-1.2.3.zip", Size: 1024, URL: "https://api.github.com/gui"},
		{Name: "jadx-1.2.3.zip", Size: 2048, URL: "https://api.github.com/tool"},
	}}
	asset, err := pickAsset(release, func(name string) bool { return jadxAssetPattern.MatchString(name) })
	if err != nil {
		t.Fatal(err)
	}
	if asset.URL != "https://api.github.com/tool" {
		t.Fatalf("picked %q", asset.URL)
	}
	if _, err = pickAsset(release, func(string) bool { return false }); err == nil {
		t.Fatal("expected an error when no asset matches")
	}
}

func TestMatchNucleiAssetForCurrentPlatform(t *testing.T) {
	osName := map[string]string{"windows": "windows", "darwin": "macos", "linux": "linux"}[runtime.GOOS]
	if osName == "" {
		t.Skip("unsupported GOOS")
	}
	arch := runtime.GOARCH
	if arch != "amd64" && arch != "arm64" {
		t.Skip("unsupported GOARCH")
	}
	exact := "nuclei_3.0.0_" + osName + "_" + arch + ".zip"
	if !matchNucleiAsset(exact) {
		t.Fatalf("expected %q to match", exact)
	}
	otherArch := "arm64"
	if arch == otherArch {
		otherArch = "amd64"
	}
	otherOS := "linux"
	if osName == otherOS {
		otherOS = "windows"
	}
	for _, wrong := range []struct{ reason, name string }{
		{"architecture", "nuclei_3.0.0_" + osName + "_" + otherArch + ".zip"},
		{"OS", "nuclei_3.0.0_" + otherOS + "_" + arch + ".zip"},
		{"extension", "nuclei_3.0.0_" + osName + "_" + arch + ".txt"},
	} {
		t.Run(wrong.reason, func(t *testing.T) {
			if matchNucleiAsset(wrong.name) {
				t.Fatalf("did not expect %q to match", wrong.name)
			}
		})
	}
}

func TestCommonZipRoot(t *testing.T) {
	entries := func(names ...string) []*zip.File {
		files := make([]*zip.File, 0, len(names))
		for _, name := range names {
			files = append(files, &zip.File{FileHeader: zip.FileHeader{Name: name}})
		}
		return files
	}
	cases := []struct {
		names []string
		want  string
	}{
		{[]string{"jadx/bin/jadx", "jadx/lib/app.jar"}, "jadx"},
		{[]string{"jadx/", "jadx/bin/jadx"}, "jadx"},
		{[]string{"a.txt", "b.txt"}, ""},
		{[]string{"tool/a", "other/b"}, ""},
		{[]string{"tool/a", "root.txt"}, ""},
	}
	for _, tc := range cases {
		if got := commonZipRoot(entries(tc.names...)); got != tc.want {
			t.Fatalf("commonZipRoot(%v) = %q, want %q", tc.names, got, tc.want)
		}
	}
}

func writeZip(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(out)
	for name, body := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractZipStripsCommonRoot(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "tool.zip")
	writeZip(t, archive, map[string][]byte{"tool/bin/run": []byte("#!/bin/sh\n"), "tool/readme.txt": []byte("hi")})
	dest := filepath.Join(dir, "out")
	if err := extractZip(context.Background(), archive, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "bin", "run")); err != nil {
		t.Fatalf("expected stripped layout: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "readme.txt")); err != nil {
		t.Fatalf("expected readme at top level: %v", err)
	}
}

func TestExtractZipRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "evil.zip")
	writeZip(t, archive, map[string][]byte{"../escaped.txt": []byte("bad")})
	dest := filepath.Join(dir, "out")
	if err := extractZip(context.Background(), archive, dest); err == nil || !strings.Contains(err.Error(), "不安全路径") {
		t.Fatalf("expected traversal rejection, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "escaped.txt")); !os.IsNotExist(err) {
		t.Fatal("traversal target was created")
	}
}

func TestExtractZipRejectsSymlinks(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "link.zip")
	out, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(out)
	header := &zip.FileHeader{Name: "link", Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0777)
	entry, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write([]byte("../escaped.txt")); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	if err = extractZip(context.Background(), archive, filepath.Join(dir, "out")); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}
}

func TestGithubSourcesPreferMirrors(t *testing.T) {
	t.Setenv("BAIZ_GITHUB_MIRROR", "https://mirror.example/,https://mirror2.example")
	direct := "https://github.com/owner/repo/releases/download/v1/tool.zip"
	got := githubSources(direct, "")
	want := []string{
		"https://mirror.example/" + direct,
		"https://mirror2.example/" + direct,
		direct,
	}
	if len(got) != len(want) {
		t.Fatalf("sources = %v", got)
	}
	for i := range want {
		if got[i].URL != want[i] {
			t.Fatalf("source %d = %q, want %q", i, got[i].URL, want[i])
		}
	}
	t.Setenv("BAIZ_GITHUB_MIRROR", "off")
	if sources := githubSources(direct, ""); len(sources) != 1 || sources[0].URL != direct {
		t.Fatalf("mirror override was not honored: %v", sources)
	}
}

func TestAssetSourcesKeepOfficialFallback(t *testing.T) {
	t.Setenv("BAIZ_GITHUB_MIRROR", "https://mirror.example")
	asset := githubAsset{URL: "https://api.github.com/assets/1", BrowserDownloadURL: "https://github.com/owner/repo/releases/download/v1/tool.zip"}
	sources := assetSources(asset)
	if len(sources) != 2 {
		t.Fatalf("sources = %v", sources)
	}
	if sources[0].URL != "https://mirror.example/"+asset.BrowserDownloadURL {
		t.Fatalf("mirror source = %q", sources[0].URL)
	}
	if sources[1].URL != asset.URL {
		t.Fatalf("official source = %q", sources[1].URL)
	}
}

func TestDownloadFromSourcesFallsBack(t *testing.T) {
	old := hostToolsClient
	t.Cleanup(func() { hostToolsClient = old })
	var calls []string
	hostToolsClient = &http.Client{Transport: fridaBootstrapTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.String())
		status, body := http.StatusOK, "payload"
		if strings.HasSuffix(r.URL.Path, "broken") {
			status, body = http.StatusBadGateway, "mirror down"
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})}
	dest := filepath.Join(t.TempDir(), "tool.zip")
	sources := []downloadSource{{URL: "https://github.com/fixture/broken"}, {URL: "https://github.com/fixture/healthy"}}
	written, err := downloadFromSources(context.Background(), sources, dest, 1<<20, int64(len("payload")), nil)
	if err != nil || written != int64(len("payload")) {
		t.Fatalf("fallback download = %d, %v", written, err)
	}
	if len(calls) != 2 {
		t.Fatal("fallback was not exercised", calls)
	}
	raw, err := os.ReadFile(dest)
	if err != nil || string(raw) != "payload" {
		t.Fatalf("content = %q, %v", raw, err)
	}
}

func TestVerifyArchiveChecksum(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "tool.zip")
	if err := os.WriteFile(archive, []byte("payload"), 0644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("payload"))
	checksums := filepath.Join(dir, "checksums.txt")
	valid := hex.EncodeToString(sum[:]) + "  tool.zip\n"
	if err := os.WriteFile(checksums, []byte(valid), 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifyArchiveChecksum(archive, checksums, "tool.zip"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checksums, []byte(strings.Repeat("0", 64)+"  tool.zip\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifyArchiveChecksum(archive, checksums, "tool.zip"); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
}

func TestToolWrapperQuotesAbsolutePaths(t *testing.T) {
	previous := ManagedToolsRoot()
	defer SetManagedToolsRoot(previous)
	root := t.TempDir()
	SetManagedToolsRoot(root)
	java := filepath.Join(root, "jdk 21", "bin", "java")
	jar := filepath.Join(root, "apktool.jar")
	if err := writeToolWrapper("apktool", toolWrapper{Java: java, JavaJar: jar}); err != nil {
		t.Fatal(err)
	}
	name, want := "apktool", `exec '`+java+`' -jar '`+jar+`' "$@"`
	if runtime.GOOS == "windows" {
		name, want = "apktool.bat", `"`+java+`" -jar "`+jar+`" %*`
	}
	raw, err := os.ReadFile(filepath.Join(root, "bin", name))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), want) {
		t.Fatalf("wrapper %q does not contain %q", raw, want)
	}
	if runtime.GOOS != "windows" {
		return
	}
	launcher := filepath.Join(root, "jadx", "bin", "jadx.bat")
	if err = os.MkdirAll(filepath.Dir(launcher), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(launcher, []byte("@echo off\r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err = writeToolWrapper("jadx", toolWrapper{Direct: launcher}); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(filepath.Join(root, "bin", "jadx.bat"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `call "`+launcher+`" %*`) {
		t.Fatalf("batch launcher is not called: %q", raw)
	}
}

func TestSanitizeVersion(t *testing.T) {
	cases := map[string]string{"v1.4.7": "1.4.7", " 2.0.0-rc1 ": "2.0.0-rc1", "v..": "latest", "": "latest", "v1/../2": "1-..-2"}
	for input, want := range cases {
		if got := sanitizeVersion(input); got != want {
			t.Fatalf("sanitizeVersion(%q) = %q, want %q", input, got, want)
		}
	}
}
