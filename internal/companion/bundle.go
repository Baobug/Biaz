// Package companion delivers the single device APK as part of the host binary.
package companion

import (
	"archive/zip"
	"baiz/internal/appidentity"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"baiz/internal/device"
)

//go:embed baiz-device.apk
var apk []byte

//go:embed bundle.json
var manifest []byte

type Artifact struct {
	Path         string   `json:"-"`
	Package      string   `json:"package"`
	Version      int      `json:"version"`
	SHA256       string   `json:"sha256"`
	Protocol     int      `json:"protocol"`
	Capabilities []string `json:"capabilities"`
}

func Digest() string { sum := sha256.Sum256(apk); return hex.EncodeToString(sum[:]) }

// Resolve materializes immutable embedded bytes into a private host cache.
// Explicit replacement APKs must implement the same single-package protocol.
func Resolve(root string) (Artifact, error) {
	var a Artifact
	if err := json.Unmarshal(manifest, &a); err != nil || a.SHA256 != Digest() {
		return a, fmt.Errorf("内置设备助手校验失败，请更新 Baiz")
	}
	path := appidentity.Env("BAIZ_DEVICE_APK")
	if path != "" {
		return inspect(path)
	}
	directory := filepath.Join(root, "device-helper", a.SHA256)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return a, err
	}
	a.Path = filepath.Join(directory, "baiz-device.apk")
	if raw, err := os.ReadFile(a.Path); err == nil {
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) == a.SHA256 {
			return a, nil
		}
	}
	f, err := os.CreateTemp(directory, ".apk-*")
	if err != nil {
		return a, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(apk)
	closeErr := f.Close()
	if err != nil {
		return a, err
	}
	if closeErr != nil {
		return a, closeErr
	}
	if err = os.Rename(f.Name(), a.Path); err != nil {
		return a, err
	}
	return a, nil
}

func inspect(path string) (Artifact, error) {
	a := Artifact{Path: path}
	identity, err := device.ReadAPKIdentity(path)
	if err != nil || identity.Package != "com.baiz.capture" {
		return a, fmt.Errorf("设备助手 APK 包名校验失败，未安装")
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return a, err
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name != "assets/baiz-companion.json" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return a, err
		}
		err = json.NewDecoder(io.LimitReader(r, 4096)).Decode(&a)
		r.Close()
		if err != nil {
			return a, err
		}
	}
	hasCapture, hasUI := false, false
	for _, c := range a.Capabilities {
		hasCapture = hasCapture || c == "capture"
		hasUI = hasUI || c == "ui"
	}
	if a.Protocol != 2 || !hasCapture || !hasUI {
		return a, fmt.Errorf("设备助手必须同时包含流量采集和界面控制（协议 2）")
	}
	a.Path, a.Package = path, identity.Package
	a.Version, err = strconv.Atoi(identity.VersionCode)
	if err != nil {
		return a, fmt.Errorf("设备助手缺少有效版本号")
	}
	f, err := os.Open(path)
	if err != nil {
		return a, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, io.LimitReader(f, 32<<20)); err != nil {
		return a, err
	}
	if info, e := f.Stat(); e != nil || info.Size() > 32<<20 {
		return a, fmt.Errorf("设备助手超过大小限制")
	}
	a.SHA256 = hex.EncodeToString(h.Sum(nil))
	return a, nil
}
