package downloads

import (
	"context"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Artifact downloads to a private staging path and verifies every source
// against the same vendor metadata before accepting it. A corrupt mirror
// therefore falls through to the official source, just like a failed request.
func Artifact(ctx context.Context, client *http.Client, address, dest string, size int64, digest hash.Hash, expected string, progress func(string, int64, int64)) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" ||
		!(u.Host == "files.pythonhosted.org" && u.Path != "" ||
			u.Host == "dl.google.com" && strings.HasPrefix(u.Path, "/android/repository/")) {
		return fmt.Errorf("无效的安装包官方下载地址")
	}
	p, ok := FromContext(ctx)
	if !ok {
		p = Policy{Mode: Official}
	}
	sources := p.Candidates(address)
	var last error
	for i, source := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		attempt, cancel := context.WithCancel(ctx)
		if i < len(sources)-1 {
			cancel()
			attempt, cancel = context.WithTimeout(ctx, 90*time.Second)
		}
		u, _ := url.Parse(source)
		stage := "下载：" + u.Host
		if i > 0 {
			stage = "镜像不可用，回退官方：" + u.Host
		}
		if progress != nil {
			progress(stage, 0, size)
		}
		last = artifactAttempt(attempt, client, source, dest, size, digest, expected, func(done int64) {
			if progress != nil {
				progress(stage, done, size)
			}
		})
		cancel()
		if last == nil {
			return nil
		}
		_ = os.Remove(dest)
	}
	return last
}

func artifactAttempt(ctx context.Context, client *http.Client, address, dest string, size int64, digest hash.Hash, expected string, progress func(int64)) error {
	if size <= 0 || digest == nil || len(expected) != digest.Size()*2 {
		return fmt.Errorf("安装包缺少有效的官方校验信息")
	}
	if _, err := hex.DecodeString(expected); err != nil {
		return fmt.Errorf("安装包校验信息无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "baiz-host-tools")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载服务 %s 返回 HTTP %d", req.URL.Host, resp.StatusCode)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	digest.Reset()
	reader := io.LimitReader(resp.Body, size+1)
	buffer := make([]byte, 128<<10)
	var received int64
	last := time.Time{}
	for {
		if err = ctx.Err(); err != nil {
			break
		}
		n, readErr := reader.Read(buffer)
		if n > 0 {
			_, err = io.MultiWriter(f, digest).Write(buffer[:n])
			if err != nil {
				break
			}
			received += int64(n)
			if time.Since(last) > 300*time.Millisecond {
				progress(received)
				last = time.Now()
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				err = readErr
			}
			break
		}
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if received != size || !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), expected) {
		algorithm := "SHA-256"
		if digest.Size() == 20 {
			algorithm = "SHA-1"
		}
		return fmt.Errorf("安装包大小或官方 %s 校验值不符，未安装", algorithm)
	}
	return nil
}
