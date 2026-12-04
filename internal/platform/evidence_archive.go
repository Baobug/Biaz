package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type EvidenceBlob struct {
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
	Role   string `json:"role"`
}
type ArchivedObservation struct {
	SourceID string          `json:"source_id"`
	Kind     string          `json:"kind"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Blobs    []EvidenceBlob  `json:"blobs,omitempty"`
	Missing  string          `json:"missing,omitempty"`
}
type EvidenceArchive struct {
	ID         string                `json:"id"`
	TaskID     string                `json:"task_id"`
	ProjectID  string                `json:"project_id"`
	FindingID  string                `json:"finding_id"`
	Version    int                   `json:"version"`
	CreatedAt  string                `json:"created_at"`
	SourceHash string                `json:"source_hash"`
	Finding    Finding               `json:"finding"`
	Items      []ArchivedObservation `json:"items"`
}

func (s *Store) evidenceBlob(raw []byte, role string) (EvidenceBlob, error) {
	h := sha256.Sum256(raw)
	digest := hex.EncodeToString(h[:])
	blob := EvidenceBlob{digest, len(raw), role}
	dir := filepath.Join(s.Root, "evidence-blobs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return blob, err
	}
	path := filepath.Join(dir, digest)
	if old, err := os.ReadFile(path); err == nil {
		if sha256.Sum256(old) != h {
			return blob, fmt.Errorf("正式证据内容哈希不匹配")
		}
		return blob, nil
	} else if !os.IsNotExist(err) {
		return blob, err
	}
	f, err := os.CreateTemp(dir, ".staging-")
	if err != nil {
		return blob, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return blob, err
}
func (s *Store) readEvidenceBlob(blob EvidenceBlob) ([]byte, error) {
	if len(blob.SHA256) != 64 || strings.Trim(blob.SHA256, "0123456789abcdef") != "" {
		return nil, bad("证据哈希无效")
	}
	raw, err := os.ReadFile(filepath.Join(s.Root, "evidence-blobs", blob.SHA256))
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(raw)
	if hex.EncodeToString(h[:]) != blob.SHA256 || len(raw) != blob.Bytes {
		return nil, fmt.Errorf("正式证据完整性校验失败")
	}
	return raw, nil
}

// Runs under the domain transaction: blob writes precede metadata commit. Failed
// commits can leave only unreferenced blobs, collected after the grace period.
func (s *Store) freezeConfirmedTx(tx *sql.Tx, t Task) error {
	root, err := s.taskDirectory(t)
	if err != nil {
		return err
	}
	for _, f := range t.Findings {
		if !reportVerified(t, f) {
			continue
		}
		previous := map[string]ArchivedObservation{}
		var previousRaw []byte
		pe := tx.QueryRow(`SELECT body FROM records WHERE kind='evidence_archive' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.finding_id')=? ORDER BY json_extract(body,'$.version') DESC LIMIT 1`, t.ID, f.ID).Scan(&previousRaw)
		if pe == nil {
			var old EvidenceArchive
			if err = json.Unmarshal(previousRaw, &old); err != nil {
				return err
			}
			for _, item := range old.Items {
				previous[item.SourceID] = item
			}
		} else if pe != sql.ErrNoRows {
			return pe
		}
		refs := append([]string{}, f.EvidenceIDs...)
		if f.DynamicValidation != nil {
			refs = append(refs, f.DynamicValidation.EvidenceIDs...)
		}
		slices.Sort(refs)
		refs = slices.Compact(refs)
		items := []ArchivedObservation{}
		seen := map[string]bool{}
		var capture func(string) error
		capture = func(ref string) error {
			if ref == "" || seen[ref] {
				return nil
			}
			seen[ref] = true
			item := ArchivedObservation{SourceID: ref, Kind: "missing"}
			children := []string{}
			for _, e := range t.Evidence {
				if e.ID == ref {
					item.Kind = e.Kind
					item.Metadata, _ = json.Marshal(e)
				}
			}
			for _, c := range t.Commands {
				if c.ID == ref || c.ItemID == ref {
					item.Kind = "command"
					item.Metadata, _ = json.Marshal(c)
				}
			}
			for _, kind := range []string{"probe_event", "device_ui_action", "device_ui_snapshot"} {
				var raw []byte
				e := tx.QueryRow("SELECT body FROM records WHERE kind=? AND id=? AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.project_id')=?", kind, ref, t.ID, t.ProjectID).Scan(&raw)
				if e != nil && e != sql.ErrNoRows {
					return e
				}
				if e == sql.ErrNoRows {
					continue
				}
				item.Kind = kind
				item.Metadata = raw
				if kind == "device_ui_action" {
					var a uiAction
					if e = json.Unmarshal(raw, &a); e != nil {
						return e
					}
					children = append(children, a.BeforeID, a.AfterID)
				}
				if kind == "device_ui_snapshot" {
					var snap uiObservation
					if e = json.Unmarshal(raw, &snap); e != nil {
						return e
					}
					for _, asset := range []struct{ path, hash, role string }{{snap.ImagePath, snap.ImageSHA256, "image"}, {snap.JSONPath, snap.JSONSHA256, "structure"}} {
						if asset.path == "" {
							continue
						}
						content, e := readReportAsset(root, asset.path, 64<<20, asset.hash)
						if e != nil {
							item.Missing += " " + asset.role + "原件不可用或校验失败"
							continue
						}
						b, e := s.evidenceBlob(content, asset.role)
						if e != nil {
							return e
						}
						item.Blobs = append(item.Blobs, b)
					}
				}
			}
			var meta, sealed []byte
			var run string
			e := tx.QueryRow("SELECT metadata,sealed,run_id FROM traffic WHERE id=? AND task_id=? AND project_id=?", ref, t.ID, t.ProjectID).Scan(&meta, &sealed, &run)
			if e != nil && e != sql.ErrNoRows {
				return e
			}
			if e == nil {
				item.Kind = "traffic"
				item.Metadata = meta
				n := s.aead.NonceSize()
				if len(sealed) < n {
					return fmt.Errorf("流量证据损坏")
				}
				raw, e := s.aead.Open(nil, sealed[:n], sealed[n:], []byte(ref+":"+t.ProjectID+":"+t.ID+":"+run))
				if e != nil {
					return fmt.Errorf("流量证据解密失败：%w", e)
				}
				b, e := s.evidenceBlob(raw, "exchange")
				if e != nil {
					return e
				}
				item.Blobs = append(item.Blobs, b)
			}
			if item.Kind == "missing" {
				item.Missing = "历史原始观察缺失或不属于本任务；保留引用，不补造证据"
			}
			if item.Missing != "" {
				if old, ok := previous[ref]; ok && old.Missing == "" {
					item = old
					if item.Kind == "device_ui_action" {
						var a uiAction
						_ = json.Unmarshal(item.Metadata, &a)
						children = append(children, a.BeforeID, a.AfterID)
					}
				}
			}
			items = append(items, item)
			for _, child := range children {
				if err := capture(child); err != nil {
					return err
				}
			}
			return nil
		}
		for _, ref := range refs {
			if err := capture(ref); err != nil {
				return err
			}
		}
		source, _ := json.Marshal([]any{t.ID, t.ProjectID, f, items})
		hash := sha256.Sum256(source)
		sourceHash := hex.EncodeToString(hash[:])
		archiveID := "evidence_archive_" + sourceHash[:32]
		if _, err := get[EvidenceArchive](tx, "evidence_archive", archiveID); err == nil {
			continue
		} else if err != errNotFound {
			return err
		}
		var count int
		if err := tx.QueryRow("SELECT count(*) FROM records WHERE kind='evidence_archive' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.finding_id')=?", t.ID, f.ID).Scan(&count); err != nil {
			return err
		}
		archive := EvidenceArchive{ID: archiveID, TaskID: t.ID, ProjectID: t.ProjectID, FindingID: f.ID, Version: count + 1, CreatedAt: now(), SourceHash: sourceHash, Finding: f, Items: items}
		if err := save(tx, "evidence_archive", archive.ID, archive); err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) freezeConfirmedEvidence(taskID string) error {
	return s.transaction(func(tx *sql.Tx) error {
		t, err := get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		return s.freezeConfirmedTx(tx, t)
	})
}

// Referenced content never expires. Serialize reference scans with archive writes.
func (s *Store) collectEvidenceBlobs(at time.Time) error {
	return s.transaction(func(tx *sql.Tx) error {
		archives, err := list[EvidenceArchive](tx, "evidence_archive")
		if err != nil {
			return err
		}
		refs := map[string]bool{}
		for _, a := range archives {
			for _, item := range a.Items {
				for _, b := range item.Blobs {
					refs[b.SHA256] = true
				}
			}
		}
		dir := filepath.Join(s.Root, "evidence-blobs")
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() || refs[entry.Name()] {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if at.Sub(info.ModTime()) >= 24*time.Hour {
				if err = os.Remove(filepath.Join(dir, entry.Name())); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) registerEvidenceArchives(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/{id}/evidence-archives", func(w http.ResponseWriter, r *http.Request) {
		out := []EvidenceArchive{}
		err := s.transaction(func(tx *sql.Tx) error {
			if _, e := get[Task](tx, "task", r.PathValue("id")); e != nil {
				return e
			}
			all, e := list[EvidenceArchive](tx, "evidence_archive")
			if e != nil {
				return e
			}
			for _, a := range all {
				if a.TaskID == r.PathValue("id") {
					out = append(out, a)
				}
			}
			return nil
		})
		respond(w, 200, out, err)
	})
	mux.HandleFunc("GET /api/tasks/{id}/evidence-archives/{archive}/blobs/{hash}", func(w http.ResponseWriter, r *http.Request) {
		var blob EvidenceBlob
		err := s.transaction(func(tx *sql.Tx) error {
			a, e := get[EvidenceArchive](tx, "evidence_archive", r.PathValue("archive"))
			if e != nil {
				return e
			}
			if a.TaskID != r.PathValue("id") {
				return errNotFound
			}
			for _, item := range a.Items {
				for _, b := range item.Blobs {
					if b.SHA256 == r.PathValue("hash") {
						blob = b
						return nil
					}
				}
			}
			return errNotFound
		})
		if err != nil {
			respond(w, 404, nil, err)
			return
		}
		raw, err := s.readEvidenceBlob(blob)
		if err != nil {
			respond(w, 500, nil, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.Copy(w, strings.NewReader(string(raw)))
	})
}
