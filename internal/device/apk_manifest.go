package device

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"unicode/utf16"
	"unicode/utf8"
)

// APKPackage reads the manifest only. It never executes APK contents or changes
// the package, signing identity or network security configuration.
func APKPackage(path string) (string, error) {
	r, e := zip.OpenReader(path)
	if e != nil {
		return "", fmt.Errorf("APK 不是可读取的 ZIP: %w", e)
	}
	defer r.Close()
	for _, f := range r.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		if f.UncompressedSize64 > 4<<20 {
			return "", fmt.Errorf("AndroidManifest.xml 超过 4 MiB")
		}
		in, e := f.Open()
		if e != nil {
			return "", e
		}
		raw, e := io.ReadAll(io.LimitReader(in, (4<<20)+1))
		in.Close()
		if e != nil {
			return "", e
		}
		if len(raw) > 4<<20 {
			return "", fmt.Errorf("AndroidManifest.xml 超限")
		}
		pkg, e := manifestPackage(raw)
		if e != nil {
			return "", e
		}
		if !packagePattern.MatchString(pkg) || len(pkg) > 200 {
			return "", fmt.Errorf("APK Manifest 包名无效")
		}
		return pkg, nil
	}
	return "", fmt.Errorf("APK 缺少 AndroidManifest.xml")
}
func manifestPackage(raw []byte) (string, error) {
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) {
		var manifest struct {
			Package string `xml:"package,attr"`
		}
		if e := xml.Unmarshal(raw, &manifest); e != nil {
			return "", e
		}
		return manifest.Package, nil
	}
	if len(raw) < 8 || binary.LittleEndian.Uint16(raw) != 3 {
		return "", fmt.Errorf("未知 Android Manifest 编码")
	}
	end := int(binary.LittleEndian.Uint32(raw[4:8]))
	header := int(binary.LittleEndian.Uint16(raw[2:4]))
	if header < 8 || end > len(raw) || end < header {
		return "", fmt.Errorf("Manifest XML 长度无效")
	}
	var pool []string
	for pos := header; pos < end; {
		if pos+8 > end {
			return "", fmt.Errorf("Manifest chunk 截断")
		}
		kind := binary.LittleEndian.Uint16(raw[pos:])
		h := int(binary.LittleEndian.Uint16(raw[pos+2:]))
		size := int(binary.LittleEndian.Uint32(raw[pos+4:]))
		if h < 8 || size < h || size > end-pos {
			return "", fmt.Errorf("Manifest chunk 长度无效")
		}
		chunk := raw[pos : pos+size]
		switch kind {
		case 1:
			var e error
			pool, e = manifestStrings(chunk, h)
			if e != nil {
				return "", e
			}
		case 0x0102:
			if h < 16 || h+20 > len(chunk) {
				return "", fmt.Errorf("Manifest element 截断")
			}
			name := binary.LittleEndian.Uint32(chunk[h+4:])
			if int64(name) >= int64(len(pool)) {
				return "", fmt.Errorf("Manifest element 名称无效")
			}
			if pool[name] != "manifest" {
				break
			}
			start := int(binary.LittleEndian.Uint16(chunk[h+8:]))
			attrSize := int(binary.LittleEndian.Uint16(chunk[h+10:]))
			count := int(binary.LittleEndian.Uint16(chunk[h+12:]))
			if start < 20 || attrSize < 20 || h+start > len(chunk) || count > (len(chunk)-h-start)/attrSize {
				return "", fmt.Errorf("Manifest attribute 长度无效")
			}
			for i := 0; i < count; i++ {
				a := chunk[h+start+i*attrSize:]
				n := binary.LittleEndian.Uint32(a[4:])
				if int64(n) >= int64(len(pool)) {
					return "", fmt.Errorf("Manifest attribute 名称无效")
				}
				if pool[n] != "package" {
					continue
				}
				v := binary.LittleEndian.Uint32(a[8:])
				if v == 0xffffffff && a[15] == 3 {
					v = binary.LittleEndian.Uint32(a[16:])
				}
				if int64(v) >= int64(len(pool)) {
					return "", fmt.Errorf("Manifest package 值无效")
				}
				return pool[v], nil
			}
		}
		pos += size
	}
	return "", fmt.Errorf("Manifest 未声明 package")
}
func manifestStrings(chunk []byte, header int) ([]string, error) {
	if header < 28 || len(chunk) < header {
		return nil, fmt.Errorf("Manifest string pool 头无效")
	}
	count := int(binary.LittleEndian.Uint32(chunk[8:]))
	flags := binary.LittleEndian.Uint32(chunk[16:])
	start := int(binary.LittleEndian.Uint32(chunk[20:]))
	if count > 65536 || count > (len(chunk)-header)/4 || start < header+count*4 || start > len(chunk) {
		return nil, fmt.Errorf("Manifest string pool 长度无效")
	}
	result := make([]string, 0, count)
	decoded := 0
	for i := 0; i < count; i++ {
		offset := int(binary.LittleEndian.Uint32(chunk[header+i*4:]))
		if offset < 0 || offset >= len(chunk)-start {
			return nil, fmt.Errorf("Manifest string offset 无效")
		}
		data := chunk[start+offset:]
		if flags&0x100 != 0 {
			_, n, e := manifestLength8(data)
			if e != nil {
				return nil, e
			}
			size, m, e := manifestLength8(data[n:])
			if e != nil {
				return nil, e
			}
			pos := n + m
			decoded += size
			if size > 256<<10 || decoded > 8<<20 {
				return nil, fmt.Errorf("Manifest 字符串预算超限")
			}
			if size > len(data)-pos-1 || data[pos+size] != 0 || !utf8.Valid(data[pos:pos+size]) {
				return nil, fmt.Errorf("Manifest UTF8 字符串无效")
			}
			result = append(result, string(data[pos:pos+size]))
		} else {
			size, n, e := manifestLength16(data)
			if e != nil {
				return nil, e
			}
			decoded += size * 2
			if size > 256<<10 || decoded > 8<<20 {
				return nil, fmt.Errorf("Manifest 字符串预算超限")
			}
			if len(data) < n+2 || size > (len(data)-n-2)/2 {
				return nil, fmt.Errorf("Manifest UTF16 字符串截断")
			}
			if binary.LittleEndian.Uint16(data[n+size*2:]) != 0 {
				return nil, fmt.Errorf("Manifest UTF16 终止符无效")
			}
			words := make([]uint16, size)
			for j := range words {
				words[j] = binary.LittleEndian.Uint16(data[n+j*2:])
			}
			result = append(result, string(utf16.Decode(words)))
		}
	}
	return result, nil
}
func manifestLength8(data []byte) (int, int, error) {
	if len(data) == 0 {
		return 0, 0, fmt.Errorf("Manifest 字符串长度截断")
	}
	if data[0]&0x80 == 0 {
		return int(data[0]), 1, nil
	}
	if len(data) < 2 {
		return 0, 0, fmt.Errorf("Manifest 字符串长度截断")
	}
	return int(data[0]&0x7f)<<8 | int(data[1]), 2, nil
}
func manifestLength16(data []byte) (int, int, error) {
	if len(data) < 2 {
		return 0, 0, fmt.Errorf("Manifest 字符串长度截断")
	}
	a := binary.LittleEndian.Uint16(data)
	if a&0x8000 == 0 {
		return int(a), 2, nil
	}
	if len(data) < 4 {
		return 0, 0, fmt.Errorf("Manifest 字符串长度截断")
	}
	return int(a&0x7fff)<<16 | int(binary.LittleEndian.Uint16(data[2:])), 4, nil
}
