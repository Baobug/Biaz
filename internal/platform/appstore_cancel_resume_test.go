package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"baiz/internal/appstore"
)

func TestAppStoreRetryWaitsUntilCancelledWriterExits(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	source := &mockAppStoreSource{download: func(ctx context.Context, _ string, dir string) (appstore.StoreDownloadResult, error) {
		_ = os.WriteFile(filepath.Join(dir, "download.apk.part"), []byte("resume bytes"), 0600)
		if calls.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			<-release
		}
		return appstore.StoreDownloadResult{}, errors.New("synthetic interruption")
	}}
	a, err := NewAppStoreIntegration(s, source)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	defer unblock()
	first, err := a.EnqueueFor(p.ID, "", "com.synthetic.app")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("download did not start")
	}
	if _, err = a.Cancel(first.ID); err != nil {
		t.Fatal(err)
	}
	_, err = a.EnqueueFor(p.ID, "", "com.synthetic.app")
	unblock()
	if err == nil {
		t.Fatal("retry reused a directory while cancelled writer still owned it")
	}
	deadline := time.Now().Add(time.Second)
	for {
		a.mu.Lock()
		_, active := a.cancels[first.ID]
		a.mu.Unlock()
		if !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled writer did not exit")
		}
		time.Sleep(time.Millisecond)
	}
	second, err := a.EnqueueFor(p.ID, "", "com.synthetic.app")
	if err != nil {
		t.Fatal(err)
	}
	if second.ResumeID != first.ID {
		t.Fatal("retry lost partial directory")
	}
	waitAppStoreJob(t, a, second.ID, "failed")
}
