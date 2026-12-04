package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStagedInputReusedAndSameSizeTamperingRepaired(t *testing.T) {
	root, sourceDir := t.TempDir(), t.TempDir()
	source := filepath.Join(sourceDir, "input")
	body := []byte("synthetic staged input")
	hash := sha256.Sum256(body)
	sample := Sample{ID: "fixture", Size: int64(len(body)), SHA256: hex.EncodeToString(hash[:])}
	if err := os.WriteFile(source, body, 0600); err != nil {
		t.Fatal(err)
	}
	relative := "captures/fixture/input"
	if err := workspaceSample(root, relative, source, sample); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, relative)
	before, _ := os.Stat(path)
	if err := workspaceSample(root, relative, source, sample); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) {
		t.Fatal("resumed input unnecessarily rewritten")
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", len(body))), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspaceSample(root, relative, source, sample); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(body) {
		t.Fatal("same-size tampering reused")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, path); err != nil {
		t.Fatal(err)
	}
	if err := workspaceSample(root, relative, source, sample); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Lstat(path)
	if !info.Mode().IsRegular() {
		t.Fatal("staging retained a symlink")
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("bad-source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspaceSample(root, relative, source, sample); err == nil {
		t.Fatal("unverified source published")
	}
	got, _ = os.ReadFile(path)
	if string(got) != "broken" {
		t.Fatal("failed staging replaced the previous input")
	}
}

func BenchmarkWorkspaceInputStreaming(b *testing.B) {
	root := b.TempDir()
	source := filepath.Join(b.TempDir(), "input")
	body := []byte(strings.Repeat("x", 4<<20))
	hash := sha256.Sum256(body)
	sample := Sample{ID: "fixture", Size: int64(len(body)), SHA256: hex.EncodeToString(hash[:])}
	if err := os.WriteFile(source, body, 0600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(sample.Size)
	b.ResetTimer()
	for range b.N {
		_ = os.Remove(filepath.Join(root, "staged"))
		if err := workspaceSample(root, "staged", source, sample); err != nil {
			b.Fatal(err)
		}
	}
}
