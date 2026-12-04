package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type reverseCacheFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type reverseCacheEntry struct {
	Version      int                `json:"version"`
	ID           string             `json:"id"`
	SampleSHA256 string             `json:"sample_sha256"`
	Job          decompileJob       `json:"job"`
	Files        []reverseCacheFile `json:"files"`
	Bytes        int64              `json:"bytes"`
}

func (rt *RuntimeIntegration) reverseCacheRoot() (string, error) {
	return workspaceDir(rt.store.Root, filepath.Join("tools", "reverse-cache", "v2"))
}

// Cache producers run in private host directories. Never promote a mutable
// agent workspace to a cross-task cache; consumers get independent verified
// copies, not hardlinks or symlinks into another task.
func (rt *RuntimeIntegration) restoreReverseCache(ctx context.Context, root string, sample Sample, job *decompileJob) (bool, error) {
	rt.decompiler.cacheMu.Lock()
	defer rt.decompiler.cacheMu.Unlock()
	base, err := rt.reverseCacheRoot()
	if err != nil {
		return false, nil
	}
	dir := filepath.Join(base, job.ID)
	cacheID := job.ID
	if _, err = os.Lstat(dir); os.IsNotExist(err) && job.Class != "" {
		entries, _ := os.ReadDir(base)
		for _, e := range entries {
			if len(e.Name()) != 64 || !e.IsDir() {
				continue
			}
			raw, e2 := os.ReadFile(filepath.Join(base, e.Name(), "summary.json"))
			if e2 != nil || len(raw) > 32768 {
				continue
			}
			var summary reverseCacheSummary
			if json.Unmarshal(raw, &summary) != nil || summary.SampleSHA256 != sample.SHA256 || summary.Profile != job.Profile || !slices.Contains(summary.Classes, job.Class) {
				continue
			}
			cacheID = e.Name()
			dir = filepath.Join(base, cacheID)
			break
		}
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return false, nil
	}
	defer r.Close()
	validCache := false
	defer func() {
		if !validCache && ctx.Err() == nil {
			_ = os.RemoveAll(dir)
		}
	}()
	f, err := r.Open("manifest.json")
	if err != nil {
		return false, nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, (32<<20)+1))
	f.Close()
	var entry reverseCacheEntry
	if err != nil || len(raw) > 32<<20 || json.Unmarshal(raw, &entry) != nil || entry.Version != 2 || entry.ID != cacheID || entry.Job.Profile != job.Profile || entry.SampleSHA256 != sample.SHA256 || len(entry.Files) > 100000 || entry.Bytes > 2<<30 || (entry.Job.Status != "completed" && entry.Job.Status != "partial") {
		return false, nil
	}
	if cacheID != job.ID {
		wanted := "output/sources/" + strings.ReplaceAll(job.Class, ".", "/") + ".java"
		found := false
		for _, f := range entry.Files {
			found = found || f.Path == wanted
		}
		if !found {
			return false, nil
		}
	}
	// Stage all verified files before exposing them in the task directory.
	staging, err := os.MkdirTemp(base, ".restore-")
	if err != nil {
		return false, nil
	}
	defer os.RemoveAll(staging)
	if err = os.Mkdir(filepath.Join(staging, "output"), 0700); err != nil {
		return false, nil
	}
	var total int64
	seen := map[string]bool{}
	for _, file := range entry.Files {
		if ctx.Err() != nil {
			return false, nil
		}
		if file.Path != "tool.log" && !strings.HasPrefix(file.Path, "output/") {
			return false, nil
		}
		if !fs.ValidPath(file.Path) || seen[file.Path] || file.Size < 0 || file.Size > 2<<30 || len(file.SHA256) != 64 {
			return false, nil
		}
		seen[file.Path] = true
		info, e := r.Lstat(file.Path)
		if e != nil || !info.Mode().IsRegular() || info.Size() != file.Size {
			return false, nil
		}
		in, e := r.Open(file.Path)
		if e != nil {
			return false, nil
		}
		dest := filepath.Join(staging, filepath.FromSlash(file.Path))
		if e = os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
			in.Close()
			return false, nil
		}
		out, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			in.Close()
			return false, nil
		}
		h := sha256.New()
		n, e := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, file.Size+1))
		in.Close()
		ce := out.Close()
		if e != nil || ce != nil || n != file.Size || hex.EncodeToString(h.Sum(nil)) != file.SHA256 {
			return false, nil
		}
		total += n
		if total > 2<<30 {
			return false, nil
		}
	}
	if total != entry.Bytes || !seen["tool.log"] {
		return false, nil
	}
	validCache = true
	if err = materializeReverseOutput(root, job, staging); err != nil {
		return false, fmt.Errorf("缓存产物投影失败；未覆盖现有文件：%w", err)
	}
	job.Status, job.Error, job.ExitCode = entry.Job.Status, entry.Job.Error, entry.Job.ExitCode
	job.ErrorKind = entry.Job.ErrorKind
	job.CacheHit, job.CacheScope = true, "sample"
	job.Progress, job.ProgressTotal = entry.Job.Progress, entry.Job.ProgressTotal
	if job.Class != "" {
		job.SourceFile = filepath.Join(job.Output, "sources", strings.ReplaceAll(job.Class, ".", string(filepath.Separator))+".java")
		job.RequestedClass = job.Class
	}
	return true, nil
}

type reverseCacheSummary struct {
	SampleSHA256 string   `json:"sample_sha256"`
	Profile      string   `json:"profile"`
	Classes      []string `json:"classes"`
	Bytes        int64    `json:"bytes"`
}

func materializeReverseOutput(root string, job *decompileJob, staging string) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	// The destination is fresh per attempt; never overwrite an agent's source
	// edits or follow a link placed in a previous artifact directory.
	if err = copyReverseTree(filepath.Join(staging, "output"), root, job.Output); err != nil {
		return err
	}
	in, err := os.Open(filepath.Join(staging, "tool.log"))
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := r.OpenFile(job.Log, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	ce := out.Close()
	if err == nil {
		err = ce
	}
	return err
}

func copyReverseTree(source, root, dest string) error {
	if _, err := workspaceDir(root, dest); err != nil {
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	return filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("逆向产物包含链接")
		}
		if d.IsDir() {
			_, err = workspaceDir(root, target)
			return err
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("逆向产物不是普通文件")
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := r.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		ce := out.Close()
		if err == nil {
			err = ce
		}
		return err
	})
}

func (rt *RuntimeIntegration) publishReverseCache(ctx context.Context, staging string, sample Sample, job decompileJob) {
	if ctx.Err() != nil || (job.Status != "completed" && job.Status != "partial") {
		return
	}
	entry := reverseCacheEntry{Version: 2, ID: job.ID, SampleSHA256: sample.SHA256, Job: job, Files: []reverseCacheFile{}}
	err := filepath.WalkDir(staging, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		info, e := d.Info()
		if e != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("缓存产物无效")
		}
		rel, e := filepath.Rel(staging, path)
		if e != nil {
			return e
		}
		rel = filepath.ToSlash(rel)
		if rel != "tool.log" && !strings.HasPrefix(rel, "output/") {
			return nil
		}
		entry.Bytes += info.Size()
		if entry.Bytes > 2<<30 || len(entry.Files) >= 100000 {
			return fmt.Errorf("静态缓存超过单项预算")
		}
		f, e := os.Open(path)
		if e != nil {
			return e
		}
		h := sha256.New()
		_, e = io.Copy(h, f)
		f.Close()
		if e != nil {
			return e
		}
		entry.Files = append(entry.Files, reverseCacheFile{Path: rel, Size: info.Size(), SHA256: hex.EncodeToString(h.Sum(nil))})
		return nil
	})
	if err != nil {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil || len(raw) > 32<<20 {
		return
	}
	base, err := rt.reverseCacheRoot()
	if err != nil {
		return
	}
	// Serializes publication/eviction, not tools or task status requests.
	rt.decompiler.cacheMu.Lock()
	defer rt.decompiler.cacheMu.Unlock()
	if err = os.WriteFile(filepath.Join(staging, "manifest.json"), raw, 0600); err != nil {
		return
	}
	classes := slices.Clone(job.Classes)
	if job.Class != "" {
		classes = append(classes, job.Class)
	}
	summaryRaw, _ := json.Marshal(reverseCacheSummary{SampleSHA256: sample.SHA256, Profile: job.Profile, Classes: classes, Bytes: entry.Bytes})
	if err = os.WriteFile(filepath.Join(staging, "summary.json"), summaryRaw, 0600); err != nil {
		return
	}
	dest := filepath.Join(base, job.ID)
	if _, err = os.Lstat(dest); err == nil {
		return
	}
	if err = os.Rename(staging, dest); err != nil {
		return
	}
	// Bounded disk cache: oldest entries are disposable copies of immutable
	// sample output. Task evidence remains in its own workspace after eviction.
	entries, _ := os.ReadDir(base)
	type item struct {
		path  string
		at    int64
		bytes int64
	}
	items := []item{}
	var total int64
	for _, d := range entries {
		if len(d.Name()) != 64 || !d.IsDir() {
			continue
		}
		info, e := d.Info()
		if e != nil {
			continue
		}
		var meta reverseCacheSummary
		f, e := os.Open(filepath.Join(base, d.Name(), "summary.json"))
		if e != nil {
			continue
		}
		e = json.NewDecoder(io.LimitReader(f, 32768)).Decode(&meta)
		f.Close()
		if e != nil {
			continue
		}
		total += meta.Bytes
		items = append(items, item{filepath.Join(base, d.Name()), info.ModTime().UnixNano(), meta.Bytes})
	}
	slices.SortFunc(items, func(a, b item) int {
		if a.at < b.at {
			return -1
		}
		if a.at > b.at {
			return 1
		}
		return 0
	})
	for len(items) > 32 || total > 8<<30 {
		old := items[0]
		items = items[1:]
		if old.path == dest {
			continue
		}
		if os.RemoveAll(old.path) == nil {
			total -= old.bytes
		}
	}
	// Recover disk space after a hard process crash. Normal jobs have a
	// ten-minute deadline; only host scratch directories older than a day go.
	for _, scratch := range []string{base, filepath.Join(rt.store.Root, "tools", "reverse-staging")} {
		entries, _ := os.ReadDir(scratch)
		for _, d := range entries {
			if !d.IsDir() || !(strings.HasPrefix(d.Name(), ".restore-") || strings.HasPrefix(d.Name(), "job-")) {
				continue
			}
			if info, e := d.Info(); e == nil && time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.RemoveAll(filepath.Join(scratch, d.Name()))
			}
		}
	}
}
