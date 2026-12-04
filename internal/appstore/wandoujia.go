// Package appstore 提供应用商店的 APK 下载源。当前实现豌豆荚（wandoujia.com）：
// 包名/应用页 → 数字应用 ID → /download 302 到 25pp CDN 直链，直链参数自带
// 包名、版本号与 MD5，可做完整性校验，无需解析页面 HTML。
package appstore

import (
	"archive/zip"
	"baiz/internal/host"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	WandoujiaDefaultBase     = "https://www.wandoujia.com"
	WandoujiaMaxAPKBytes     = 2 << 30
	wandoujiaDownloadTimeout = 15 * time.Minute
	wandoujiaResumeAttempts  = 8
	wandoujiaUserAgent       = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36"
)

// WandoujiaSource 下载豌豆荚上的最新版本 APK。
type WandoujiaSource struct {
	Base           string
	StoreAllowHost func(string) bool
	AllowHost      func(string) bool
	IconAllowHost  func(string) bool
	MaxAPKBytes    int64
	RetryDelay     time.Duration
	Transport      http.RoundTripper
	resolve        *http.Client
	search         *http.Client
}

func NewWandoujia() *WandoujiaSource {
	searchJar, _ := cookiejar.New(nil)
	return &WandoujiaSource{
		Base:           WandoujiaDefaultBase,
		StoreAllowHost: WandoujiaStoreHostAllowed,
		AllowHost:      WandoujiaHostAllowed,
		IconAllowHost:  WandoujiaIconHostAllowed,
		MaxAPKBytes:    WandoujiaMaxAPKBytes,
		RetryDelay:     time.Second,
		resolve:        &http.Client{Timeout: 30 * time.Second, CheckRedirect: noRedirect},
		// 搜索地址会 302 到 /search/<token>，必须跟随重定向；302 会 Set-Cookie，
		// 中文关键词的落页没有 cookie 只返回空壳页，所以要带 cookiejar。
		search: &http.Client{Timeout: 30 * time.Second, Jar: searchJar},
	}
}

// Source is the small adapter surface used by the platform and synthetic tests.
type Source interface {
	Search(context.Context, string) ([]StoreSearchResult, error)
	Lookup(context.Context, string) (StoreApp, error)
	FetchIcon(context.Context, string) ([]byte, string, error)
	Download(context.Context, string, string) (StoreDownloadResult, error)
}

func WandoujiaStoreHostAllowed(host string) bool {
	host = strings.ToLower(host)
	return host == "wandoujia.com" || strings.HasSuffix(host, ".wandoujia.com")
}

func checkedURL(raw string, allowed func(string) bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("仅允许无用户信息的 HTTP(S) 商店地址")
	}
	if allowed == nil || !allowed(strings.ToLower(u.Hostname())) {
		return nil, fmt.Errorf("非白名单主机 %s", u.Hostname())
	}
	return u, nil
}

func (w *WandoujiaSource) storeAllowed() func(string) bool {
	if w.StoreAllowHost != nil {
		return w.StoreAllowHost
	}
	return WandoujiaStoreHostAllowed
}

func (w *WandoujiaSource) client(timeout time.Duration, allowed func(string) bool, jar http.CookieJar) *http.Client {
	return &http.Client{Timeout: timeout, Transport: w.Transport, Jar: jar, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("重定向次数过多")
		}
		_, err := checkedURL(r.URL.String(), allowed)
		return err
	}}
}

// WandoujiaHostAllowed 限制下载目标只允许豌豆荚/PP助手（同属阿里 CDN）域名，防止 302 开放重定向。
func WandoujiaHostAllowed(host string) bool {
	h := strings.ToLower(host)
	return h == "wandoujia.com" || strings.HasSuffix(h, ".wandoujia.com") ||
		h == "25pp.com" || strings.HasSuffix(h, ".25pp.com")
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// StoreApp 是一次解析得到的应用条目。
type StoreApp struct {
	AppID       string `json:"app_id"`
	Package     string `json:"package"`
	Name        string `json:"name"`
	VersionName string `json:"version_name"`
	VersionCode string `json:"version_code"`
	DetailURL   string `json:"detail_url"`
	MD5         string `json:"md5,omitempty"`
	DownloadURL string `json:"-"`
}

// StoreSearchResult 是搜索页的一条应用结果。
type StoreSearchResult struct {
	AppID       string `json:"app_id"`
	Package     string `json:"package"`
	Name        string `json:"name"`
	VersionName string `json:"version_name"`
	VersionCode string `json:"version_code"`
	Icon        string `json:"icon"`
	Installs    string `json:"installs,omitempty"`
	DetailURL   string `json:"detail_url"`
}

// StoreDownloadResult 是落盘后的下载结果。
type StoreDownloadResult struct {
	Package     string `json:"package"`
	Name        string `json:"name"`
	VersionCode string `json:"version_code"`
	VersionName string `json:"version_name"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	MD5         string `json:"md5"`
}

// Lookup 解析应用引用（包名 / 数字 ID / 豌豆荚应用页 URL），不下载。
func (w *WandoujiaSource) Lookup(ctx context.Context, ref string) (StoreApp, error) {
	id, err := w.appID(ctx, ref)
	if err != nil {
		return StoreApp{}, err
	}
	resp, err := w.get(ctx, w.resolve, w.Base+"/apps/"+id+"/download")
	if err != nil {
		return StoreApp{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return StoreApp{}, fmt.Errorf("豌豆荚下载端点返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	location := resp.Header.Get("Location")
	base := resp.Request.URL
	locationURL, err := url.Parse(location)
	if err != nil {
		return StoreApp{}, fmt.Errorf("下载跳转地址无效: %w", err)
	}
	if location == "" {
		return StoreApp{}, errors.New("下载端点未提供跳转地址")
	}
	target, err := checkedURL(base.ResolveReference(locationURL).String(), w.downloadAllowed())
	if err != nil {
		return StoreApp{}, err
	}
	query := target.Query()
	entry := StoreApp{
		AppID:       id,
		Package:     query.Get("pkg"),
		Name:        query.Get("fname"),
		VersionCode: query.Get("vcode"),
		MD5:         strings.ToLower(query.Get("md5")),
		DownloadURL: target.String(),
		VersionName: query.Get("vname"),
		DetailURL:   WandoujiaDefaultBase + "/apps/" + id,
	}
	if entry.Package == "" {
		entry.Package = id
	}
	if !isPackageName(entry.Package) || !digits(entry.VersionCode) {
		return StoreApp{}, errors.New("下载元数据的包名或版本号无效")
	}
	if entry.MD5 != "" {
		b, e := hex.DecodeString(entry.MD5)
		if e != nil || len(b) != md5.Size {
			return StoreApp{}, errors.New("下载摘要格式无效")
		}
	}
	if entry.Name == "" {
		entry.Name = entry.Package
	}
	if entry.VersionCode == "" {
		return StoreApp{}, errors.New("下载直链缺少版本号，放弃下载")
	}
	return entry, nil
}

// Download 下载最新版本到 destDir（必须为绝对路径），校验 MD5 与 APK 结构后落盘为
// <destDir>/<pkg>-<vcode>.apk。
func (w *WandoujiaSource) Download(ctx context.Context, ref, destDir string) (StoreDownloadResult, error) {
	return w.DownloadWithProgress(ctx, ref, destDir, nil)
}

func (w *WandoujiaSource) DownloadWithProgress(ctx context.Context, ref, destDir string, progress func(int64, int64)) (StoreDownloadResult, error) {
	entry, err := w.Lookup(ctx, ref)
	if err != nil {
		return StoreDownloadResult{}, err
	}
	if !filepath.IsAbs(destDir) {
		return StoreDownloadResult{}, errors.New("destination directory must be an absolute path")
	}
	if err := os.MkdirAll(destDir, 0o750); err != nil {
		return StoreDownloadResult{}, fmt.Errorf("create download directory: %w", err)
	}

	temporary := resumePartPath(destDir, entry)
	final := filepath.Join(destDir, entry.Package+"-"+entry.VersionCode+".apk")
	// 失败时保留半成品，下一次下载按 包名+版本+直链指纹 复用并续传。
	if err := w.streamVerifiedAPKWithProgress(ctx, entry, temporary, progress); err != nil {
		return StoreDownloadResult{}, err
	}
	if err := os.Rename(temporary, final); err != nil {
		return StoreDownloadResult{}, fmt.Errorf("publish downloaded APK: %w", err)
	}
	digest, size, err := fileSHA256(final)
	if err != nil {
		_ = os.Remove(final)
		return StoreDownloadResult{}, err
	}
	return StoreDownloadResult{
		Package: entry.Package, Name: entry.Name, VersionCode: entry.VersionCode,
		Path: final, Size: size, SHA256: digest, MD5: entry.MD5, VersionName: entry.VersionName,
	}, nil
}

// newDownloadClient 每一跳重定向都过域名白名单，防止 CDN 302 把下载带到任意外部主机。
func (w *WandoujiaSource) newDownloadClient() *http.Client {
	return w.client(wandoujiaDownloadTimeout, w.downloadAllowed(), nil)
}

func (w *WandoujiaSource) downloadAllowed() func(string) bool {
	if w.AllowHost != nil {
		return w.AllowHost
	}
	return WandoujiaHostAllowed
}

// streamVerifiedAPK 把 CDN 内容写入 destination 并校验 MD5 与 APK 结构。
// CDN（ucdl.25pp.com）对大文件的长连接不稳定，实测几百 MB 常在半途被掐断，
// 因此按已写入字节数用 Range 续传重试；MD5 顺序累计，续传不破坏完整性校验。
func (w *WandoujiaSource) streamVerifiedAPK(ctx context.Context, entry StoreApp, destination string) error {
	return w.streamVerifiedAPKWithProgress(ctx, entry, destination, nil)
}

func (w *WandoujiaSource) streamVerifiedAPKWithProgress(ctx context.Context, entry StoreApp, destination string, progress func(int64, int64)) error {
	if _, err := checkedURL(entry.DownloadURL, w.downloadAllowed()); err != nil {
		return err
	}
	maximum := w.MaxAPKBytes
	if maximum <= 0 {
		maximum = WandoujiaMaxAPKBytes
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		return fmt.Errorf("open download file: %w", err)
	}
	discard := false
	defer func() {
		if discard {
			// Clear rejected bytes while the download lock is still held.
			_ = file.Truncate(0)
			if runtime.GOOS != "windows" {
				_ = os.Remove(destination)
			}
		}
		_ = file.Close()
		if discard && runtime.GOOS == "windows" {
			// Windows cannot remove the file until its open handle is closed.
			_ = os.Remove(destination)
		}
	}()
	if err = host.TryLock(file); err != nil {
		return fmt.Errorf("该应用已有下载正在进行，请等待完成后再试")
	}
	md5Hash := md5.New()
	shaHash := sha256.New()
	sink := io.MultiWriter(file, md5Hash, shaHash)
	download := w.newDownloadClient()

	var total int64
	// 复用上次中断留下的半成品：字节重放进哈希以恢复校验状态，再从该偏移续传。
	if info, statErr := file.Stat(); statErr == nil && info.Size() > 0 {
		if info.Size() > maximum {
			if err = file.Truncate(0); err != nil {
				return fmt.Errorf("reset download file: %w", err)
			}
		} else {
			if _, err = file.Seek(0, io.SeekStart); err == nil {
				_, err = io.CopyN(io.MultiWriter(md5Hash, shaHash), file, info.Size())
			}
			if err != nil {
				return fmt.Errorf("resume partial download: %w", err)
			}
			total = info.Size()
		}
	}
	var lastErr error = errors.New("下载未开始")
	for attempt := 0; attempt < wandoujiaResumeAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * w.RetryDelay):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.DownloadURL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", wandoujiaUserAgent)
		req.Header.Set("Accept-Encoding", "identity")
		if total > 0 {
			req.Header.Set("Range", "bytes="+strconv.FormatInt(total, 10)+"-")
		}
		resp, err := download.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && total > 0 {
			// 416 alone does not prove the partial file is complete.
			declared := strings.TrimPrefix(resp.Header.Get("Content-Range"), "bytes */")
			remoteSize, rangeErr := strconv.ParseInt(declared, 10, 64)
			resp.Body.Close()
			if (rangeErr != nil || remoteSize != total) && entry.MD5 == "" {
				return errors.New("CDN 返回 416，但无法确认断点文件完整，已保留半成品")
			}
			lastErr = nil
			break
		}
		if resp.StatusCode == http.StatusOK && total > 0 {
			// 服务端忽略 Range：推倒重来。
			if err := file.Truncate(0); err != nil {
				resp.Body.Close()
				return fmt.Errorf("reset download file: %w", err)
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				resp.Body.Close()
				return fmt.Errorf("rewind download file: %w", err)
			}
			md5Hash.Reset()
			shaHash.Reset()
			total = 0
		} else if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			return fmt.Errorf("CDN 下载返回 %d", resp.StatusCode)
		}
		rangeTotal := int64(0)
		if resp.StatusCode == http.StatusPartialContent {
			start, end, size, err := contentRange(resp.Header.Get("Content-Range"))
			if err != nil || start != total {
				resp.Body.Close()
				return fmt.Errorf("CDN 续传响应范围无效: Content-Range=%q, 期望起点=%d", resp.Header.Get("Content-Range"), total)
			}
			if resp.ContentLength >= 0 && resp.ContentLength != end-start+1 {
				resp.Body.Close()
				return errors.New("CDN 续传响应长度与范围不一致")
			}
			rangeTotal = size
		}
		if resp.ContentLength > maximum-total {
			resp.Body.Close()
			discard = true
			return fmt.Errorf("APK 超过 %d 字节上限", maximum)
		}
		expectedTotal := int64(0)
		if resp.ContentLength >= 0 {
			expectedTotal = total + resp.ContentLength
		}
		if rangeTotal > 0 {
			expectedTotal = rangeTotal
		}
		if progress != nil {
			progress(total, expectedTotal)
		}
		writer := io.Writer(sink)
		if progress != nil {
			writer = &progressWriter{writer: sink, base: total, total: expectedTotal, update: progress}
		}
		written, copyErr := io.Copy(writer, io.LimitReader(resp.Body, maximum-total+1))
		resp.Body.Close()
		total += written
		if total > maximum {
			discard = true
			return fmt.Errorf("APK 超过 %d 字节上限", maximum)
		}
		if copyErr == nil {
			if rangeTotal > total {
				lastErr = fmt.Errorf("CDN 仅返回部分区间，已接收 %d/%d 字节", total, rangeTotal)
				continue
			}
			if rangeTotal > 0 && total != rangeTotal {
				return errors.New("CDN 实际内容长度与总范围不一致")
			}
			lastErr = nil
			break
		}
		lastErr = fmt.Errorf("下载中断（已接收 %d 字节）: %w", total, copyErr)
	}
	if lastErr != nil {
		return fmt.Errorf("download APK: %w", lastErr)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("flush download file: %w", err)
	}
	if total > maximum {
		return fmt.Errorf("APK 超过 %d 字节上限", maximum)
	}
	if entry.MD5 != "" && hex.EncodeToString(md5Hash.Sum(nil)) != entry.MD5 {
		discard = true
		return errors.New("下载内容 MD5 与直链声明不一致，可能被篡改，已丢弃")
	}
	// LockFileEx makes a second handle unable to read the locked bytes on
	// Windows. Validate using the same locked handle used for the download.
	if err := validateAPKReader(file, total); err != nil {
		discard = true
		return err
	}
	return nil
}

type progressWriter struct {
	writer               io.Writer
	base, total, written int64
	update               func(int64, int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, e := p.writer.Write(b)
	p.written += int64(n)
	p.update(p.base+p.written, p.total)
	return n, e
}

// resumePartPath 断点续传半成品路径：同 包名+版本+直链/MD5 指纹 复用同一文件。
func resumePartPath(destDir string, entry StoreApp) string {
	fingerprint := entry.DownloadURL
	if entry.MD5 != "" {
		fingerprint = "md5:" + strings.ToLower(entry.MD5)
	}
	key := sha256.Sum256([]byte(fingerprint))
	return filepath.Join(destDir, fmt.Sprintf(".%s-%s-%s.apk.part", entry.Package, entry.VersionCode, hex.EncodeToString(key[:6])))
}

func contentRangeStart(value string) (int64, error) {
	start, _, _, err := contentRange(value)
	return start, err
}

func contentRange(value string) (int64, int64, int64, error) {
	if !strings.HasPrefix(value, "bytes ") {
		return 0, 0, 0, errors.New("missing bytes unit")
	}
	rangeAndSize := strings.SplitN(strings.TrimPrefix(value, "bytes "), "/", 2)
	if len(rangeAndSize) != 2 {
		return 0, 0, 0, errors.New("missing range size")
	}
	bounds := strings.SplitN(rangeAndSize[0], "-", 2)
	if len(bounds) != 2 || bounds[0] == "" || bounds[1] == "" {
		return 0, 0, 0, errors.New("invalid range bounds")
	}
	start, err := strconv.ParseInt(bounds[0], 10, 64)
	if err != nil || start < 0 {
		return 0, 0, 0, errors.New("invalid range start")
	}
	end, err := strconv.ParseInt(bounds[1], 10, 64)
	if err != nil || end < start {
		return 0, 0, 0, errors.New("invalid range end")
	}
	size, err := strconv.ParseInt(rangeAndSize[1], 10, 64)
	if err != nil || size <= 0 || end >= size {
		return 0, 0, 0, errors.New("invalid range size")
	}
	return start, end, size, nil
}

func ValidateAPKStructure(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("下载内容不是有效的 APK（ZIP）文件: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("下载内容不是有效的 APK（ZIP）文件: %w", err)
	}
	return validateAPKReader(file, info.Size())
}

func validateAPKReader(file io.ReaderAt, size int64) error {
	archive, err := zip.NewReader(file, size)
	if err != nil {
		return fmt.Errorf("下载内容不是有效的 APK（ZIP）文件: %w", err)
	}
	for _, entry := range archive.File {
		if entry.Name == "AndroidManifest.xml" && !entry.FileInfo().IsDir() && entry.UncompressedSize64 > 0 && entry.UncompressedSize64 <= 16<<20 {
			file, err := entry.Open()
			if err != nil {
				return fmt.Errorf("APK manifest 无法读取: %w", err)
			}
			_, err = io.Copy(io.Discard, io.LimitReader(file, (16<<20)+1))
			file.Close()
			if err != nil {
				return fmt.Errorf("APK manifest 校验失败: %w", err)
			}
			return nil
		}
	}
	return errors.New("下载内容缺少 AndroidManifest.xml，不是有效 APK")
}

func fileSHA256(path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

var (
	searchItemSplit = regexp.MustCompile(`<li class="search-item`)
	checkButtonAttr = regexp.MustCompile(`<a[^>]*class="detail-check-btn"[^>]*>`)
	appDataAttr     = regexp.MustCompile(`data-app-(\w+)="([^"]*)"`)
	installCount    = regexp.MustCompile(`>([\d.]+[万亿]?人安装)<`)
)

// Search 按关键词搜索豌豆荚应用。豌豆荚没有公开搜索 API，
// 这里解析搜索页 li.search-item 内 detail-check-btn 按钮上的结构化 data 属性。
// 豌豆荚的英文索引按小写匹配，原样关键词 0 结果时自动用小写重试一次。
func (w *WandoujiaSource) Search(ctx context.Context, query string) ([]StoreSearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 500 {
		return nil, errors.New("请输入搜索关键词")
	}
	results, err := w.searchOnce(ctx, query)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		if lowered := strings.ToLower(query); lowered != query {
			return w.searchOnce(ctx, lowered)
		}
	}
	return results, nil
}

func (w *WandoujiaSource) searchOnce(ctx context.Context, query string) ([]StoreSearchResult, error) {
	var jar http.CookieJar
	if w.search != nil {
		jar = w.search.Jar
	}
	client := w.client(30*time.Second, w.storeAllowed(), jar)
	resp, err := w.get(ctx, client, w.Base+"/search?key="+url.QueryEscape(query)+"&source=index")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("豌豆荚搜索返回 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 4<<20 {
		return nil, errors.New("搜索响应超过 4 MiB")
	}
	results := parseSearchResults(string(body))
	for i := range results {
		if _, e := checkedURL(results[i].Icon, w.iconAllowed()); e != nil {
			results[i].Icon = ""
		}
	}
	return results, nil
}

func parseSearchResults(page string) []StoreSearchResult {
	chunks := searchItemSplit.Split(page, -1)
	results := make([]StoreSearchResult, 0, len(chunks))
	for _, chunk := range chunks[1:] {
		button := checkButtonAttr.FindString(chunk)
		if button == "" {
			continue
		}
		entry := StoreSearchResult{}
		for _, match := range appDataAttr.FindAllStringSubmatch(button, -1) {
			value := html.UnescapeString(match[2])
			switch match[1] {
			case "id":
				entry.AppID = value
			case "pname":
				entry.Package = value
			case "name":
				entry.Name = value
			case "vname":
				entry.VersionName = value
			case "vcode":
				entry.VersionCode = value
			case "icon":
				entry.Icon = value
			}
		}
		if !isPackageName(entry.Package) || !digits(entry.AppID) {
			continue
		}
		if install := installCount.FindStringSubmatch(chunk); install != nil {
			entry.Installs = install[1]
		}
		entry.DetailURL = WandoujiaDefaultBase + "/apps/" + entry.AppID
		results = append(results, entry)
	}
	return results
}

// WandoujiaIconHostAllowed 限制图标代理只访问豌豆荚系图片 CDN，防止借道 SSRF。
func WandoujiaIconHostAllowed(host string) bool {
	h := strings.ToLower(host)
	return strings.HasSuffix(h, ".25pp.com") || h == "25pp.com" ||
		strings.HasSuffix(h, ".pp.uc.cn") || h == "pp.uc.cn"
}

// FetchIcon 拉取图标字节（≤4MB），供后端代理给前端，避免直连 CDN 的防盗链与 SSRF。
func (w *WandoujiaSource) FetchIcon(ctx context.Context, raw string) ([]byte, string, error) {
	allowed := w.iconAllowed()
	parsed, err := checkedURL(raw, allowed)
	if err != nil {
		return nil, "", err
	}
	client := w.client(20*time.Second, allowed, nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", wandoujiaUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if !allowed(resp.Request.URL.Hostname()) {
		return nil, "", fmt.Errorf("图标最终响应来自非白名单主机 %s", resp.Request.URL.Hostname())
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("图标源返回 %d", resp.StatusCode)
	}
	contentType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || (contentType != "image/png" && contentType != "image/jpeg" && contentType != "image/webp" && contentType != "image/gif") {
		return nil, "", errors.New("图标源返回的不是支持的位图格式")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > 4<<20 {
		return nil, "", errors.New("图标超过 4MB 限制")
	}
	actual, _, _ := mime.ParseMediaType(http.DetectContentType(data))
	if actual != contentType {
		return nil, "", errors.New("图标内容与声明的位图类型不一致")
	}
	return data, contentType, nil
}

func (w *WandoujiaSource) iconAllowed() func(string) bool {
	if w.IconAllowHost != nil {
		return w.IconAllowHost
	}
	return WandoujiaIconHostAllowed
}

func digits(value string) bool {
	if value == "" || len(value) > 32 {
		return false
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// ValidateRef performs only input validation; it does not contact a store or resolve DNS.
func ValidateRef(ref string) error {
	w := NewWandoujia()
	return w.validateRef(ref)
}
func (w *WandoujiaSource) validateRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if len(ref) == 0 || len(ref) > 2000 {
		return errors.New("请提供有效包名、应用 ID 或官方应用页链接")
	}
	if strings.Contains(ref, ":") || strings.HasPrefix(ref, "//") {
		u, e := checkedURL(ref, w.storeAllowed())
		if e != nil {
			return e
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) != 2 || parts[0] != "apps" || !digits(parts[1]) {
			return errors.New("官方应用页链接必须为 /apps/数字ID")
		}
		return nil
	}
	if !digits(ref) && !isPackageName(ref) {
		return errors.New("应用引用不是有效包名或数字 ID")
	}
	return nil
}

// appID 把包名 / 数字 ID / 应用页 URL 归一为豌豆荚数字应用 ID。
func (w *WandoujiaSource) appID(ctx context.Context, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if err := w.validateRef(ref); err != nil {
		return "", err
	}
	if parsed, err := url.Parse(ref); err == nil && parsed.Host != "" {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) >= 2 && parts[0] == "apps" && parts[1] != "" {
			ref = parts[1]
		}
	}
	if digits(ref) {
		return ref, nil
	}
	if !isPackageName(ref) {
		return "", fmt.Errorf("%s 不是有效的包名", ref)
	}
	resp, err := w.get(ctx, w.resolve, w.Base+"/apps/"+url.PathEscape(ref))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return "", fmt.Errorf("豌豆荚上不存在应用 %s", ref)
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		location, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			return "", fmt.Errorf("应用跳转地址无效: %w", err)
		}
		base := resp.Request.URL
		target, err := checkedURL(base.ResolveReference(location).String(), w.storeAllowed())
		if err != nil {
			return "", err
		}
		parts := strings.Split(strings.Trim(target.Path, "/"), "/")
		if len(parts) == 2 && parts[0] == "apps" && digits(parts[1]) {
			return parts[1], nil
		}
		return "", fmt.Errorf("无法从跳转地址解析应用 %s 的 ID", ref)
	default:
		return "", fmt.Errorf("解析应用 %s 时豌豆荚返回 %d", ref, resp.StatusCode)
	}
}

func isPackageName(ref string) bool {
	if len(ref) == 0 || len(ref) > 200 {
		return false
	}
	for _, part := range strings.Split(ref, ".") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
				return false
			}
		}
	}
	return true
}

func (w *WandoujiaSource) get(ctx context.Context, client *http.Client, target string) (*http.Response, error) {
	if _, err := checkedURL(target, w.storeAllowed()); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", wandoujiaUserAgent)
	copyClient := *client
	copyClient.Transport = w.Transport
	return copyClient.Do(req)
}
