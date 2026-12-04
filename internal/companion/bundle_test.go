package companion

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEmbeddedBundleWorksWithoutSDKAndRepairsCache(t *testing.T) {
	t.Setenv("BAIZ2_DEVICE_APK", "")
	root := t.TempDir()
	a, err := Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := inspect(a.Path)
	if err != nil || identity.SHA256 != Digest() || identity.Protocol != 2 {
		t.Fatal(identity, err)
	}
	if err := os.WriteFile(a.Path, []byte("corrupt cache"), 0600); err != nil {
		t.Fatal(err)
	}
	repaired, err := Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(repaired.Path); err != nil {
		t.Fatal("did not restore embedded bytes", err)
	}
	info, err := os.Stat(repaired.Path)
	// Windows permissions come from the parent ACL, not Unix mode bits.
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("cache is not private", info, err)
	}
}

func TestExplicitBundleMustBeUnifiedAndInvalidOverrideDoesNotFallBack(t *testing.T) {
	t.Setenv("BAIZ2_DEVICE_APK", filepath.Join(t.TempDir(), "missing.apk"))
	if _, err := Resolve(t.TempDir()); err == nil {
		t.Fatal("invalid override silently ignored")
	}
	path := filepath.Join(t.TempDir(), "broken.apk")
	if err := os.WriteFile(path, []byte("not an apk"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BAIZ2_DEVICE_APK", path)
	if _, err := Resolve(t.TempDir()); err == nil {
		t.Fatal("invalid APK installed")
	}
}
