package platform

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

type reverseToolRequest struct {
	Tool     string   `json:"tool"`
	SampleID string   `json:"sample_id"`
	Class    string   `json:"class,omitempty"`
	Classes  []string `json:"classes,omitempty"`
	Mode     string   `json:"mode,omitempty"`
	Member   string   `json:"member,omitempty"`
	Retry    bool     `json:"retry,omitempty"`
}

var dexMember = regexp.MustCompile(`^classes(?:[2-9]|[1-9][0-9]+)?\.dex$`)
var nativeMember = regexp.MustCompile(`^lib/[A-Za-z0-9_-]+/[A-Za-z0-9_.+-]+\.so$`)

// Profiles accept selectors, never an executable, shell fragment or arbitrary
// argv. Device/Frida operations continue through the existing device tools.
func reverseToolBinary(tc Toolchain, request reverseToolRequest) (string, error) {
	tool := ""
	switch request.Tool {
	case "jadx":
		if len(request.Class) > 400 || request.Class != "" && !decompileClass.MatchString(request.Class) || request.Member != "" {
			return "", bad("JADX 类名无效")
		}
		if !tc.JadxCLIReady() {
			return "", bad("JADX / JDK 不可用")
		}
		return tc.JadxCLIPath(), nil
	case "apktool":
		tool = "apktool"
	case "manifest":
		tool = "apkanalyzer"
	case "dex_index":
		if request.Class != "" || len(request.Classes) > 0 || request.Member != "" {
			return "", bad("类索引不接受额外选择器")
		}
		return "builtin:dex-index:v2", nil
	case "dexdump":
		tool = "dexdump"
		if len(request.Member) > 100 || !dexMember.MatchString(request.Member) {
			return "", bad("DEX 成员须为 classes.dex 或 classesN.dex")
		}
	case "apk_signatures":
		tool = "apksigner"
	case "native_strings":
		tool = "strings"
		if len(request.Member) > 300 || !nativeMember.MatchString(request.Member) {
			return "", bad("native 成员须为 lib/<ABI>/<name>.so")
		}
	default:
		return "", bad("未注册的逆向工具")
	}
	if request.Class != "" || request.Tool != "dexdump" && request.Tool != "native_strings" && request.Member != "" {
		return "", bad("该工具不接受此类名或成员参数")
	}
	if (tool == "apktool" || tool == "apkanalyzer" || tool == "apksigner") && tc.JavaHome == "" {
		return "", bad("JDK 不可用")
	}
	for _, entry := range tc.Tools {
		if entry.ID == tool && entry.Available && entry.Path != "" {
			return entry.Path, nil
		}
	}
	return "", bad("逆向工具不可用：" + tool)
}

func reverseToolArgs(source, output string, job *decompileJob) ([]string, error) {
	switch job.Tool {
	case "", "jadx":
		args := []string{"--no-res", "-j", "4", "-d", output}
		if job.Class != "" {
			args = append(args, "--single-class", job.Class)
		}
		return append(args, source), nil
	case "apktool":
		// No -f: retries use a fresh directory and never remove existing output.
		return []string{"d", "-j", "4", "-p", filepath.Join(output, "framework"), "-o", filepath.Join(output, "decoded"), source}, nil
	case "manifest":
		return []string{"manifest", "print", source}, nil
	case "dex_index":
		return []string{"dex", "packages", "--defined-only", source}, nil
	case "apk_signatures":
		return []string{"verify", "--print-certs", source}, nil
	case "dexdump", "native_strings":
		input, err := extractReverseMember(source, job.Member, output)
		if err != nil {
			return nil, err
		}
		if job.Tool == "dexdump" {
			return []string{"-d", input}, nil
		}
		return []string{"-a", "-n", "8", input}, nil
	}
	return nil, bad("未注册的逆向工具")
}

func extractReverseMember(source, member, output string) (string, error) {
	archive, err := zip.OpenReader(source)
	if err != nil {
		return "", err
	}
	defer archive.Close()
	var selected *zip.File
	for _, entry := range archive.File {
		if entry.Name == member {
			if selected != nil {
				return "", bad("样本存在重复成员，拒绝歧义输入")
			}
			selected = entry
		}
	}
	const maximum = 256 << 20
	if selected == nil {
		return "", bad("样本中不存在所选成员")
	}
	if selected.FileInfo().IsDir() || selected.Mode()&os.ModeSymlink != 0 || selected.UncompressedSize64 > maximum {
		return "", bad("所选成员无效或超过256MiB")
	}
	input, err := selected.Open()
	if err != nil {
		return "", err
	}
	defer input.Close()
	path := filepath.Join(output, "input"+filepath.Ext(member))
	dest, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	n, copyErr := io.Copy(dest, io.LimitReader(input, maximum+1))
	closeErr := dest.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > maximum || uint64(n) != selected.UncompressedSize64 {
		return "", fmt.Errorf("样本成员大小不匹配")
	}
	return path, nil
}
