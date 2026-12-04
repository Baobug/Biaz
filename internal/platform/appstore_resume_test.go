package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"baiz/internal/appstore"
)

func TestAppStorePartialSurvivesCloseAndResumesNewJob(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	body := syntheticStoreAPK(t)
	source := &mockAppStoreSource{download: func(_ context.Context, _ string, dir string) (appstore.StoreDownloadResult, error) {
		if err := os.WriteFile(filepath.Join(dir, "download.apk.part"), body[:len(body)/2], 0600); err != nil {
			return appstore.StoreDownloadResult{}, err
		}
		return appstore.StoreDownloadResult{}, errors.New("synthetic disconnection")
	}}
	a, err := NewAppStoreIntegration(s, source)
	if err != nil {
		t.Fatal(err)
	}
	first, err := a.EnqueueFor(p.ID, "", "com.synthetic.app")
	if err != nil {
		t.Fatal(err)
	}
	waitAppStoreJob(t, a, first.ID, "failed")
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	source.download = func(_ context.Context, _ string, dir string) (appstore.StoreDownloadResult, error) {
		partial, err := os.ReadFile(filepath.Join(dir, "download.apk.part"))
		if err != nil || string(partial) != string(body[:len(body)/2]) {
			return appstore.StoreDownloadResult{}, errors.New("resume bytes lost")
		}
		path := filepath.Join(dir, "complete.apk")
		if err = os.WriteFile(path, body, 0600); err != nil {
			return appstore.StoreDownloadResult{}, err
		}
		_ = os.Remove(filepath.Join(dir, "download.apk.part"))
		sum := sha256.Sum256(body)
		return appstore.StoreDownloadResult{Package: "com.synthetic.app", Name: "synthetic", VersionCode: "1", Path: path, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}, nil
	}
	a, err = NewAppStoreIntegration(s, source)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	second, err := a.EnqueueFor(p.ID, "", "com.synthetic.app")
	if err != nil {
		t.Fatal(err)
	}
	result := waitAppStoreJob(t, a, second.ID, "completed")
	if result.ResumeID != first.ID || result.SampleID == "" {
		t.Fatal("new job did not resume old directory", result)
	}
}
