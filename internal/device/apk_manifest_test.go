package device

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func binaryManifest() []byte {
	strings := []string{"manifest", "package", "com.baiz.test"}
	data := []byte{}
	offsets := []uint32{}
	for _, s := range strings {
		offsets = append(offsets, uint32(len(data)))
		data = append(data, byte(len(s)), byte(len(s)))
		data = append(data, []byte(s)...)
		data = append(data, 0)
	}
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	pool := new(bytes.Buffer)
	for _, v := range []any{uint16(1), uint16(28), uint32(28 + 12 + len(data)), uint32(3), uint32(0), uint32(0x100), uint32(40), uint32(0)} {
		binary.Write(pool, binary.LittleEndian, v)
	}
	binary.Write(pool, binary.LittleEndian, offsets)
	pool.Write(data)
	element := new(bytes.Buffer)
	for _, v := range []any{uint16(0x102), uint16(16), uint32(56), uint32(1), uint32(0xffffffff), uint32(0xffffffff), uint32(0), uint16(20), uint16(20), uint16(1), uint16(0), uint16(0), uint16(0), uint32(0xffffffff), uint32(1), uint32(2), uint16(8), uint8(0), uint8(3), uint32(2)} {
		binary.Write(element, binary.LittleEndian, v)
	}
	out := new(bytes.Buffer)
	binary.Write(out, binary.LittleEndian, uint16(3))
	binary.Write(out, binary.LittleEndian, uint16(8))
	binary.Write(out, binary.LittleEndian, uint32(8+pool.Len()+element.Len()))
	out.Write(pool.Bytes())
	out.Write(element.Bytes())
	return out.Bytes()
}
func TestAPKManifestXMLBinaryAndBounds(t *testing.T) {
	for _, raw := range [][]byte{[]byte(`<manifest package="com.baiz.test"/>`), binaryManifest()} {
		pkg, e := manifestPackage(raw)
		if e != nil || pkg != "com.baiz.test" {
			t.Fatal(pkg, e)
		}
		for i := 0; i < len(raw); i++ {
			manifestPackage(raw[:i])
		}
	}
	path := filepath.Join(t.TempDir(), "test.apk")
	file, _ := os.Create(path)
	w := zip.NewWriter(file)
	entry, _ := w.Create("AndroidManifest.xml")
	entry.Write(binaryManifest())
	w.Close()
	file.Close()
	pkg, e := APKPackage(path)
	if e != nil || pkg != "com.baiz.test" {
		t.Fatal(pkg, e)
	}
}
func FuzzManifestPackage(f *testing.F) {
	f.Add(binaryManifest())
	f.Add([]byte(`<manifest package="com.baiz.test"/>`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) <= 4<<20 {
			manifestPackage(b)
		}
	})
}

type stagingRunner struct {
	t    *testing.T
	path string
}

func (r *stagingRunner) Run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	if len(args) >= 4 && args[2] == "install" {
		r.path = args[3]
		if filepath.Ext(r.path) != ".apk" {
			r.t.Error("ADB received non-APK suffix", r.path)
		}
		info, e := os.Stat(r.path)
		if e != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
			r.t.Error("staging file not private", e)
		}
		pkg, e := APKPackage(r.path)
		if e != nil || pkg != "com.baiz.test" {
			r.t.Error("staged content invalid", pkg, e)
		}
		if len(args) != 4 {
			r.t.Error("unexpected destructive install flags", args)
		}
		return []byte("Success\n"), nil
	}
	return nil, nil
}
func TestLabInstallsBlobAsPrivateAPKAndRemovesStaging(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.blob")
	file, _ := os.Create(path)
	w := zip.NewWriter(file)
	entry, _ := w.Create("AndroidManifest.xml")
	entry.Write(binaryManifest())
	w.Close()
	file.Close()
	runner := &stagingRunner{t: t}
	manager := NewManager(&memoryRegistry{}, Options{Runner: runner})
	defer manager.Close()
	lab := &Lab{manager: manager, binary: "fake-adb", Serial: "emulator-test"}
	pkg, e := lab.EnsureAPK(context.Background(), path)
	if e != nil || pkg != "com.baiz.test" {
		t.Fatal(pkg, e)
	}
	if _, e = os.Stat(runner.path); !os.IsNotExist(e) {
		t.Fatal("staging leaked", e)
	}
	if _, e = os.Stat(path); e != nil {
		t.Fatal("sample source changed", e)
	}
}

func TestLabDoesNotInstallWhenUserDeclines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.blob")
	file, _ := os.Create(path)
	z := zip.NewWriter(file)
	entry, _ := z.Create("AndroidManifest.xml")
	entry.Write(binaryManifest())
	z.Close()
	file.Close()
	runner := &stagingRunner{t: t}
	manager := NewManager(&memoryRegistry{}, Options{Runner: runner})
	defer manager.Close()
	lab := &Lab{manager: manager, binary: "fake-adb", Serial: "emulator-test"}
	if _, err := lab.EnsureAPKWithInstall(context.Background(), path, false); err == nil {
		t.Fatal("declined install silently proceeded")
	}
	if runner.path != "" {
		t.Fatal("APK installed despite explicit decline")
	}
}
