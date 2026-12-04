package device

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type DeepLinkRoute struct {
	ID        string              `json:"id"`
	Component string              `json:"component"`
	Filter    int                 `json:"filter_index"`
	Scheme    string              `json:"scheme"`
	Host      string              `json:"host"`
	Port      string              `json:"port,omitempty"`
	URI       string              `json:"uri"`
	Exported  string              `json:"exported"`
	Enabled   string              `json:"enabled"`
	Browsable bool                `json:"browsable"`
	View      bool                `json:"view"`
	Paths     map[string][]string `json:"path_constraints"`
}

type manifestEvent struct {
	name  string
	attrs map[string]string
	end   bool
}

func APKDeepLinks(path string) ([]DeepLinkRoute, error) {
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
		in, err := f.Open()
		if err != nil {
			return nil, err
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
	events, err := decodeManifestEvents(raw)
	if err != nil {
		return nil, err
	}
	return manifestDeepLinks(events)
}

func decodeManifestEvents(raw []byte) ([]manifestEvent, error) {
	result := []manifestEvent{}
	add := func(e manifestEvent) error {
		if len(result) >= 100000 || len(e.attrs) > 256 {
			return fmt.Errorf("Manifest 结构超过分析上限")
		}
		result = append(result, e)
		return nil
	}
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) {
		d := xml.NewDecoder(bytes.NewReader(raw))
		for {
			t, err := d.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			e := manifestEvent{}
			switch t := t.(type) {
			case xml.StartElement:
				e.name = t.Name.Local
				e.attrs = map[string]string{}
				for _, a := range t.Attr {
					e.attrs[a.Name.Local] = a.Value
				}
			case xml.EndElement:
				e.name = t.Name.Local
				e.end = true
			default:
				continue
			}
			if err := add(e); err != nil {
				return nil, err
			}
		}
		return result, nil
	}
	if len(raw) < 8 || binary.LittleEndian.Uint16(raw) != 3 {
		return nil, fmt.Errorf("Manifest XML 编码无效")
	}
	end, header := int(binary.LittleEndian.Uint32(raw[4:])), int(binary.LittleEndian.Uint16(raw[2:]))
	if header < 8 || end > len(raw) || end < header {
		return nil, fmt.Errorf("Manifest XML 长度无效")
	}
	var pool []string
	value := func(index uint32) (string, error) {
		if int64(index) >= int64(len(pool)) {
			return "", fmt.Errorf("Manifest 字符串索引无效")
		}
		return pool[index], nil
	}
	for pos := header; pos < end; {
		if pos+8 > end {
			return nil, fmt.Errorf("Manifest chunk 截断")
		}
		kind, h, size := binary.LittleEndian.Uint16(raw[pos:]), int(binary.LittleEndian.Uint16(raw[pos+2:])), int(binary.LittleEndian.Uint32(raw[pos+4:]))
		if h < 8 || size < h || size > end-pos {
			return nil, fmt.Errorf("Manifest chunk 长度无效")
		}
		chunk := raw[pos : pos+size]
		switch kind {
		case 1:
			var err error
			pool, err = manifestStrings(chunk, h)
			if err != nil {
				return nil, err
			}
		case 0x0102, 0x0103:
			if h < 16 || h+8 > size {
				return nil, fmt.Errorf("Manifest element 截断")
			}
			name, err := value(binary.LittleEndian.Uint32(chunk[h+4:]))
			if err != nil {
				return nil, err
			}
			e := manifestEvent{name: name, end: kind == 0x0103, attrs: map[string]string{}}
			if !e.end {
				if h+20 > size {
					return nil, fmt.Errorf("Manifest attributes 截断")
				}
				start, stride, count := int(binary.LittleEndian.Uint16(chunk[h+8:])), int(binary.LittleEndian.Uint16(chunk[h+10:])), int(binary.LittleEndian.Uint16(chunk[h+12:]))
				if stride < 20 || count > 256 || start < 20 || h+start+count*stride > size {
					return nil, fmt.Errorf("Manifest attributes 无效")
				}
				for i := 0; i < count; i++ {
					a := chunk[h+start+i*stride:]
					n, err := value(binary.LittleEndian.Uint32(a[4:]))
					if err != nil {
						return nil, err
					}
					rawIndex, data := binary.LittleEndian.Uint32(a[8:]), binary.LittleEndian.Uint32(a[16:])
					v := ""
					if rawIndex != 0xffffffff {
						v, err = value(rawIndex)
					} else {
						switch a[15] {
						case 3:
							v, err = value(data)
						case 18:
							v = strconv.FormatBool(data != 0)
						case 16, 17:
							v = strconv.FormatUint(uint64(data), 10)
						default:
							v = fmt.Sprintf("@resource:0x%x", data)
						}
					}
					if err != nil {
						return nil, err
					}
					e.attrs[n] = v
				}
			}
			if err := add(e); err != nil {
				return nil, err
			}
		}
		pos += size
	}
	return result, nil
}

func manifestDeepLinks(events []manifestEvent) ([]DeepLinkRoute, error) {
	result := []DeepLinkRoute{}
	pkg, component, exported, enabled, appEnabled := "", "", "", "true", "true"
	filterIndex := 0
	inFilter := false
	view, browsable := false, false
	schemes := []string{}
	authorities := [][2]string{}
	paths := map[string][]string{}
	appendUnique := func(xs []string, v string) []string {
		for _, x := range xs {
			if x == v {
				return xs
			}
		}
		return append(xs, v)
	}
	flag := func(v, defaultValue string) string {
		if v == "" {
			return defaultValue
		}
		if v == "true" || v == "false" {
			return v
		}
		return "unknown"
	}
	for _, e := range events {
		if !e.end {
			switch e.name {
			case "manifest":
				pkg = e.attrs["package"]
			case "application":
				appEnabled = flag(e.attrs["enabled"], "true")
			case "activity", "activity-alias":
				component = e.attrs["name"]
				if strings.HasPrefix(component, ".") {
					component = pkg + component
				} else if !strings.Contains(component, ".") {
					component = pkg + "." + component
				}
				exported = flag(e.attrs["exported"], "true")
				enabled = flag(e.attrs["enabled"], "true")
				if appEnabled != "true" {
					enabled = appEnabled
				}
			case "intent-filter":
				if component != "" {
					inFilter = true
					filterIndex++
					view = false
					browsable = false
					schemes = nil
					authorities = nil
					paths = map[string][]string{}
				}
			case "action":
				if inFilter && e.attrs["name"] == "android.intent.action.VIEW" {
					view = true
				}
			case "category":
				if inFilter && e.attrs["name"] == "android.intent.category.BROWSABLE" {
					browsable = true
				}
			case "data":
				if inFilter {
					if v := e.attrs["scheme"]; v != "" {
						schemes = appendUnique(schemes, v)
					}
					if host := e.attrs["host"]; host != "" {
						a := [2]string{host, e.attrs["port"]}
						found := false
						for _, old := range authorities {
							found = found || old == a
						}
						if !found {
							authorities = append(authorities, a)
						}
					}
					for _, k := range []string{"path", "pathPrefix", "pathPattern", "pathAdvancedPattern", "pathSuffix"} {
						if v := e.attrs[k]; v != "" {
							paths[k] = appendUnique(paths[k], v)
						}
					}
				}
			}
		} else {
			if e.name == "intent-filter" && inFilter {
				if len(authorities) == 0 {
					authorities = append(authorities, [2]string{})
				}
				if len(schemes)*len(authorities) > 10000-len(result) {
					return nil, fmt.Errorf("深链组合超过10000条，拒绝不完整索引")
				}
				for _, scheme := range schemes {
					for _, a := range authorities {
						uri := scheme + ":"
						if a[0] != "" {
							uri += "//" + a[0]
							if a[1] != "" {
								uri += ":" + a[1]
							}
						}
						h := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%s|%s", component, filterIndex, scheme, uri)))
						result = append(result, DeepLinkRoute{ID: hex.EncodeToString(h[:12]), Component: component, Filter: filterIndex, Scheme: scheme, Host: a[0], Port: a[1], URI: uri, Exported: exported, Enabled: enabled, Browsable: browsable, View: view, Paths: paths})
					}
				}
				inFilter = false
			}
			if e.name == "activity" || e.name == "activity-alias" {
				component = ""
			}
		}
	}
	return result, nil
}
