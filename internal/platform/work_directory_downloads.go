package platform

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (a *AppStoreIntegration) stageDirectory(job AppStoreDownloadJob) (string, error) {
	if !safeStorageID(job.ID) {
		return "", bad("下载记录标识无效")
	}
	root := job.StorageRoot
	if root == "" {
		root = a.store.Root
	}
	if err := requireStorageDirectory(root); err != nil {
		return "", err
	}
	directoryID := job.ID
	if job.ResumeID != "" {
		if !safeStorageID(job.ResumeID) {
			return "", bad("下载断点标识无效")
		}
		directoryID = job.ResumeID
	}
	return workspaceDir(root, filepath.Join("appstore-downloads", directoryID))
}

func downloadHasPartial(directory string) bool {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".apk.part") {
			return true
		}
	}
	return false
}

func validPublicationID(id string) bool {
	if !strings.HasPrefix(id, "sample_") || len(id) != 31 {
		return false
	}
	for _, c := range strings.TrimPrefix(id, "sample_") {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Remove only registered staging directories or directories bearing Baiz's
// publication marker. Unrelated files in a chosen working directory survive.
func (a *AppStoreIntegration) cleanupDownloadStaging(recover bool) error {
	jobs, err := a.Jobs()
	if err != nil {
		return err
	}
	roots := map[string]map[string]bool{}
	add := func(root, id string) {
		if roots[root] == nil {
			roots[root] = map[string]bool{}
		}
		if id != "" {
			roots[root][id] = true
		}
	}
	add(filepath.Dir(a.dir), "")
	add(a.store.Root, "")
	for _, job := range jobs {
		root := job.StorageRoot
		if root == "" {
			root = a.store.Root
		}
		add(root, job.ID)
	}
	for root, known := range roots {
		parent := filepath.Join(root, "appstore-downloads")
		info, err := os.Lstat(parent)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("下载暂存目录包含符号链接或非目录")
		}
		entries, err := os.ReadDir(parent)
		if err != nil {
			return err
		}
		anchor, err := os.OpenRoot(parent)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !safeStorageID(name) {
				continue
			}
			owned := known[name]
			if entry.IsDir() {
				marker, markerErr := anchor.ReadFile(filepath.Join(name, "sample-publication"))
				if markerErr == nil {
					sampleID := string(marker)
					if !validPublicationID(sampleID) {
						anchor.Close()
						return fmt.Errorf("下载发布标记损坏，已保留暂存文件")
					}
					owned = true
					if recover {
						err = a.store.transaction(func(tx *sql.Tx) error {
							_, err := get[Sample](tx, "sample", sampleID)
							if err == errNotFound {
								if _, err = workspaceDir(root, "samples"); err != nil {
									return err
								}
								err = os.Remove(filepath.Join(root, "samples", sampleID+".blob"))
								if os.IsNotExist(err) {
									return nil
								}
							}
							return err
						})
						if err != nil {
							anchor.Close()
							return err
						}
					}
				} else if !os.IsNotExist(markerErr) {
					anchor.Close()
					return markerErr
				}
			}
			if owned {
				if entry.IsDir() && downloadHasPartial(filepath.Join(parent, name)) {
					continue
				}
				if err = anchor.RemoveAll(name); err != nil {
					anchor.Close()
					return err
				}
			}
		}
		anchor.Close()
		if !recover {
			_ = os.Remove(parent)
		}
	}
	return nil
}
