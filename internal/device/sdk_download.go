package device

import (
	"archive/zip"
	"baiz/internal/downloads"
	"baiz/internal/host"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const androidRepository = "https://dl.google.com/android/repository/"

type sdkRepository struct {
	Packages []sdkPackage `xml:"remotePackage"`
}
type sdkPackage struct {
	Path       string `xml:"path,attr"`
	ChannelRef struct {
		Ref string `xml:"ref,attr"`
	} `xml:"channelRef"`
	Archives []sdkArchive `xml:"archives>archive"`
}
type sdkArchive struct {
	Host     string `xml:"host-os"`
	Arch     string `xml:"host-arch"`
	Complete struct {
		Size     int64  `xml:"size"`
		URL      string `xml:"url"`
		Checksum struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"checksum"`
	} `xml:"complete"`
}

func officialSDKURL(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.Host == "dl.google.com" && u.User == nil && strings.HasPrefix(u.Path, "/android/repository/")
}
func sdkHTTPClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !(officialSDKURL(req.URL.String()) || downloads.AllowedArtifactURL(req.Context(), req.URL)) {
			return errors.New("拒绝非官方 Android 下载地址")
		}
		return nil
	}}
}
func officialGet(ctx context.Context, client *http.Client, address string) (*http.Response, error) {
	if !officialSDKURL(address) {
		return nil, errors.New("无效的 Android 官方下载地址")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", address, nil)
	if e != nil {
		return nil, e
	}
	response, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	if response.StatusCode != 200 {
		response.Body.Close()
		return nil, fmt.Errorf("Android 下载服务返回 HTTP %d", response.StatusCode)
	}
	return response, nil
}
func commandArchive(data []byte, host, arch string) (sdkArchive, error) {
	var repo sdkRepository
	if err := xml.Unmarshal(data, &repo); err != nil {
		return sdkArchive{}, err
	}
	if host == "darwin" {
		host = "macosx"
	}
	if arch == "amd64" {
		arch = "x64"
	}
	if arch == "arm64" {
		arch = "aarch64"
	}
	for _, p := range repo.Packages {
		if p.Path != "cmdline-tools;latest" || p.ChannelRef.Ref != "channel-0" {
			continue
		}
		for _, a := range p.Archives {
			if a.Host != host || (a.Arch != "" && a.Arch != arch) {
				continue
			}
			if a.Complete.Size <= 0 || a.Complete.Size > 512<<20 {
				return sdkArchive{}, errors.New("命令行工具下载大小异常")
			}
			if !officialSDKURL(androidRepository + a.Complete.URL) {
				return sdkArchive{}, errors.New("命令行工具下载地址异常")
			}
			return a, nil
		}
	}
	return sdkArchive{}, errors.New("官方仓库未提供适配本机的稳定版命令行工具")
}
func (m *Manager) installCommandTools(ctx context.Context, progress ProgressFunc) error {
	var policyErr error
	ctx, policyErr = m.downloadContext(ctx)
	if policyErr != nil {
		return policyErr
	}

	if progress != nil {
		progress(SDKProgress{Stage: "读取 Android 官方工具版本"})
	}
	client := sdkHTTPClient()
	metaCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, e := officialGet(metaCtx, client, androidRepository+"repository2-3.xml")
	if e != nil {
		return e
	}
	data, e := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
	response.Body.Close()
	if e != nil {
		return e
	}
	if len(data) > 8<<20 {
		return errors.New("Android 仓库索引过大")
	}
	archive, e := commandArchive(data, runtime.GOOS, runtime.GOARCH)
	if e != nil {
		return e
	}
	parent := filepath.Join(m.sdkRoot(), "cmdline-tools")
	if e = os.MkdirAll(parent, 0755); e != nil {
		return e
	}
	stage, e := os.MkdirTemp(parent, ".baiz-install-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	var digest hash.Hash
	switch archive.Complete.Checksum.Type {
	case "sha1":
		digest = sha1.New()
	case "sha256":
		digest = sha256.New()
	default:
		return errors.New("不支持的官方校验算法")
	}
	if e = downloads.Artifact(ctx, client, androidRepository+archive.Complete.URL, filepath.Join(stage, "tools.zip"), archive.Complete.Size, digest, strings.TrimSpace(archive.Complete.Checksum.Value), func(stage string, done, total int64) {
		if progress != nil {
			progress(SDKProgress{Stage: stage, Bytes: done, Total: total})
		}
	}); e != nil {
		return e
	}
	if progress != nil {
		progress(SDKProgress{Stage: "校验并解压 Android 命令行工具", Bytes: archive.Complete.Size, Total: archive.Complete.Size})
	}
	dest := filepath.Join(stage, "unpacked")
	if e = extractCommandTools(ctx, filepath.Join(stage, "tools.zip"), dest); e != nil {
		return e
	}
	if host.FindExecutable(filepath.Join(dest, "bin"), "sdkmanager") == "" || host.FindExecutable(filepath.Join(dest, "bin"), "avdmanager") == "" {
		return errors.New("官方工具包缺少可执行 sdkmanager / avdmanager")
	}
	final := filepath.Join(parent, "latest")
	if _, e = os.Lstat(final); !errors.Is(e, os.ErrNotExist) {
		return errors.New("cmdline-tools/latest 已存在；请先检查不完整安装，Baiz 不覆盖已有目录")
	}
	return os.Rename(dest, final)
}

func extractCommandTools(ctx context.Context, archive, dest string) error {
	r, e := zip.OpenReader(archive)
	if e != nil {
		return e
	}
	defer r.Close()
	if len(r.File) > 10000 {
		return errors.New("工具包文件数量异常")
	}
	if e = os.MkdirAll(dest, 0755); e != nil {
		return e
	}
	var expanded int64
	for _, entry := range r.File {
		if e = ctx.Err(); e != nil {
			return e
		}
		name := strings.TrimSuffix(entry.Name, "/")
		if name == "cmdline-tools" {
			continue
		}
		if !strings.HasPrefix(name, "cmdline-tools/") || strings.Contains(name, "\\") {
			return errors.New("工具包包含意外路径")
		}
		rel := strings.TrimPrefix(name, "cmdline-tools/")
		clean := filepath.Clean(filepath.FromSlash(rel))
		if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || entry.Mode()&os.ModeSymlink != 0 {
			return errors.New("工具包包含不安全路径或符号链接")
		}
		path := filepath.Join(dest, clean)
		if entry.FileInfo().IsDir() {
			if e = os.MkdirAll(path, 0755); e != nil {
				return e
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return errors.New("工具包包含非普通文件")
		}
		if entry.UncompressedSize64 > 1<<30 {
			return errors.New("工具包解压大小异常")
		}
		expanded += int64(entry.UncompressedSize64)
		if expanded > 1<<30 {
			return errors.New("工具包解压大小超限")
		}
		if e = os.MkdirAll(filepath.Dir(path), 0755); e != nil {
			return e
		}
		src, err := entry.Open()
		if err != nil {
			return err
		}
		mode := os.FileMode(0644)
		if entry.Mode()&0111 != 0 {
			mode = 0755
		}
		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			src.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(src, int64(entry.UncompressedSize64)+1))
		closeErr := out.Close()
		src.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
