package device

import (
	"archive/zip"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// APKIdentity contains manifest facts, never a version inferred from traffic.
type APKIdentity struct {
	AppName     string                       `json:"app_name,omitempty"`
	Package     string                       `json:"package"`
	VersionName string                       `json:"version_name,omitempty"`
	VersionCode string                       `json:"version_code,omitempty"`
	MinSDK      int                          `json:"min_sdk,omitempty"`
	TargetSDK   int                          `json:"target_sdk,omitempty"`
	Permissions int                          `json:"permissions,omitempty"`
	Components  map[string]APKComponentCount `json:"components,omitempty"`
}

// APKComponentCount separates components exported by an explicit attribute from
// those exported only because an intent-filter is present and exported is unset.
type APKComponentCount struct {
	Exported int `json:"exported"`
	Default  int `json:"default_exported,omitempty"`
}

type manifestComponent struct {
	element, kind, exported, enabled string
	filter                           bool
}

// manifestProfile counts only what the manifest declares. A missing uses-sdk
// leaves the SDK levels at zero; nothing is inferred from the file name.
func manifestProfile(events []manifestEvent) (minSDK, targetSDK, permissions int, components map[string]APKComponentCount) {
	components = map[string]APKComponentCount{}
	declared := []manifestComponent{}
	seen := map[string]bool{}
	var current *manifestComponent
	applicationEnabled := true
	for _, e := range events {
		if e.end {
			if current != nil && e.name == current.element {
				declared = append(declared, *current)
				current = nil
			}
			continue
		}
		switch e.name {
		case "uses-sdk":
			minSDK, _ = strconv.Atoi(e.attrs["minSdkVersion"])
			targetSDK, _ = strconv.Atoi(e.attrs["targetSdkVersion"])
		case "uses-permission", "uses-permission-sdk-23", "uses-permission-sdk-m":
			if name := e.attrs["name"]; name != "" && !seen[name] {
				seen[name] = true
				permissions++
			}
		case "application":
			applicationEnabled = e.attrs["enabled"] != "false"
		case "activity", "activity-alias", "service", "receiver", "provider":
			current = &manifestComponent{element: e.name, kind: strings.TrimSuffix(e.name, "-alias"), exported: e.attrs["exported"], enabled: e.attrs["enabled"]}
			if !applicationEnabled {
				current.enabled = "false"
			}
		case "intent-filter":
			if current != nil {
				current.filter = true
			}
		}
	}
	for _, c := range declared {
		if !componentExported(c, targetSDK) {
			continue
		}
		count := components[c.kind]
		count.Exported++
		if c.exported != "true" && c.exported != "false" {
			count.Default++
		}
		components[c.kind] = count
	}
	return minSDK, targetSDK, permissions, components
}

// Exported follows Android's defaults: an explicit attribute wins, a provider
// is private on modern targets, and any other component with an intent-filter
// is public unless the manifest says otherwise.
func componentExported(c manifestComponent, targetSDK int) bool {
	if c.enabled == "false" {
		return false
	}
	switch c.exported {
	case "true":
		return true
	case "false":
		return false
	}
	if c.kind == "provider" {
		return targetSDK > 0 && targetSDK < 17
	}
	return c.filter
}

// ReadAPKManifest returns the raw (possibly binary XML) AndroidManifest.xml.
func ReadAPKManifest(path string) ([]byte, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var raw []byte
	for _, f := range r.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		if raw != nil || f.UncompressedSize64 > 4<<20 {
			return nil, fmt.Errorf("Manifest 重复或超过4 MiB")
		}
		in, e := f.Open()
		if e != nil {
			return nil, e
		}
		raw, err = io.ReadAll(io.LimitReader(in, (4<<20)+1))
		in.Close()
		if err != nil || len(raw) > 4<<20 {
			return nil, fmt.Errorf("Manifest 读取失败或超限")
		}
	}
	if raw == nil {
		return nil, fmt.Errorf("APK 缺少 Manifest")
	}
	return raw, nil
}

// APKApplicationClass decodes "<application android:name>" from raw manifest bytes.
func APKApplicationClass(raw []byte) (string, error) {
	events, err := decodeManifestEvents(raw)
	if err != nil {
		return "", err
	}
	for _, e := range events {
		if !e.end && e.name == "application" {
			return e.attrs["name"], nil
		}
	}
	return "", fmt.Errorf("Manifest 未声明 application 类")
}

func ReadAPKApplicationClass(path string) (string, error) {
	raw, err := ReadAPKManifest(path)
	if err != nil {
		return "", err
	}
	return APKApplicationClass(raw)
}

func ReadAPKIdentity(path string) (APKIdentity, error) {
	var result APKIdentity
	r, err := zip.OpenReader(path)
	if err != nil {
		return result, err
	}
	defer r.Close()
	var raw []byte
	for _, f := range r.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		if raw != nil || f.UncompressedSize64 > 4<<20 {
			return result, fmt.Errorf("Manifest 重复或超过4 MiB")
		}
		in, e := f.Open()
		if e != nil {
			return result, e
		}
		raw, err = io.ReadAll(io.LimitReader(in, (4<<20)+1))
		in.Close()
		if err != nil || len(raw) > 4<<20 {
			return result, fmt.Errorf("Manifest 读取失败或超限")
		}
	}
	if raw == nil {
		return result, fmt.Errorf("APK 缺少 Manifest")
	}
	events, err := decodeManifestEvents(raw)
	if err != nil {
		return result, err
	}
	if len(events) == 0 || events[0].name != "manifest" || events[0].end {
		return result, fmt.Errorf("Manifest 根元素无效")
	}
	for _, e := range events {
		if !e.end && e.name == "application" {
			result.AppName = validAppLabel(e.attrs["label"])
		}
		if e.end || e.name != "manifest" {
			continue
		}
		if result.Package != "" {
			return APKIdentity{}, fmt.Errorf("Manifest 根元素重复")
		}
		result.Package, result.VersionName, result.VersionCode = e.attrs["package"], e.attrs["versionName"], e.attrs["versionCode"]
		if len(result.VersionName) > 256 || strings.ContainsAny(result.VersionName, "\r\n\x00") {
			return APKIdentity{}, fmt.Errorf("Manifest 版本名称无效或过长")
		}
		if !packagePattern.MatchString(result.Package) || len(result.Package) > 200 {
			return APKIdentity{}, fmt.Errorf("Manifest 包名无效")
		}
		if major := e.attrs["versionCodeMajor"]; major != "" {
			hi, e1 := strconv.ParseUint(major, 10, 32)
			lo, e2 := strconv.ParseUint(result.VersionCode, 10, 32)
			if e1 != nil || e2 != nil {
				return APKIdentity{}, fmt.Errorf("Manifest 版本号无效")
			}
			result.VersionCode = strconv.FormatUint(hi<<32|lo, 10)
		}
	}
	if result.Package == "" {
		return result, fmt.Errorf("Manifest 未声明包名")
	}
	result.MinSDK, result.TargetSDK, result.Permissions, result.Components = manifestProfile(events)
	return result, nil
}
